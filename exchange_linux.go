// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import (
	"context"
	"slices"
	"time"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/zh3/internal/qpack"
	"code.hybscloud.com/zh3/internal/wire"
	"code.hybscloud.com/zh3/internal/wt"
	q "code.hybscloud.com/zqic"
)

// Exchange identifies a request and response by its immutable stream ID.
// Its operations run on the connection owner, including from callbacks.
type Exchange struct {
	s  *stream
	id q.StreamID
}

// ID returns the original QUIC stream ID, even after retirement.
func (x Exchange) ID() uint64 { return uint64(x.id) }

func (s *stream) exchange() Exchange { return Exchange{s, s.id} }
func (x Exchange) live() bool {
	return x.s != nil && x.s.id == x.id && x.s.c != nil && x.s.c.cause == nil && x.s.cause == nil
}

// Result runs once per admitted command. n counts accepted body bytes,
// excluding framing. It is zero for headers and FIN. A nil error denotes
// local acceptance. The input loan ends when this callback returns.
type Result func(x Exchange, n int, err error)

// Request validates and copies a client's initial fields before consuming a
// stream ID. ErrWouldBlock retains nothing. Use WaitRequest for a wake.
//
// Confirm peer support before using a scheme other than https. Only local
// file URIs such as file:/ready may omit both :authority and Host.
func (c *Conn) Request(fields []Field, done Result) (Exchange, error) {
	s, err := c.requestSlot()
	if err != nil {
		return Exchange{}, err
	}
	var m message
	h, code := m.headers(fields, requestFields)
	if code != 0 {
		return Exchange{}, code.asError()
	}
	if h.protocol != "" && (!c.config.ExtendedConnect || !c.peer.Connect) {
		return Exchange{}, ErrState
	}
	mode := c.connectMode(h)
	if code := h.checkCapsules(mode.capsules()); code != 0 {
		return Exchange{}, code.asError()
	}
	if mode == wtConnect {
		if !c.negotiated() || c.parent != nil || h.scheme != "https" || !c.offerProtocols(fields) {
			return Exchange{}, ErrState
		}
	}
	if err := s.encode(fields, h, c); err != nil {
		return Exchange{}, err
	}
	st, err := c.f.OpenStream()
	if err != nil {
		return Exchange{}, err
	}
	if err = s.bind(c, st.ID, request); err != nil {
		c.Abort(err)
		return Exchange{}, err
	}
	c.active++
	s.out = m
	s.requestInfo(&h, mode, fields)
	s.tx.done = done
	s.write = true
	return s.exchange(), nil
}

// The CONNECT mode determines how to interpret DATA and which callbacks
// remain due. Policy and handler refusals can have the same HTTP status.
type connectMode uint8

const (
	noConnect connectMode = iota
	rawConnect
	capsuleConnect
	proxyConnect
	wtConnect
	wtHandlerRefused
	wtPolicyRefused
)

func (c *Conn) connectMode(h section) connectMode {
	switch {
	case h.method != "CONNECT":
		return noConnect
	case h.protocol == wt.Protocol:
		return wtConnect
	case h.protocol == "connect-udp" || h.protocol == "connect-ip":
		// Both protocols require capsules even when OnData receives
		// the encoded bytes (RFC 9298 §3 and RFC 9484 §4).
		return proxyConnect
	case h.protocol != "" && c.config.OnCapsule != nil:
		return capsuleConnect
	default:
		return rawConnect
	}
}

func (m connectMode) capsules() bool {
	return m == capsuleConnect || m == proxyConnect || m == wtConnect
}

func (m connectMode) discardInput() bool {
	return m == wtHandlerRefused || m == wtPolicyRefused
}

func (s *stream) requestInfo(h *section, mode connectMode, fields []Field) {
	s.head, s.connect = h.method == "HEAD", mode
	s.initialPriority(fields)
	// The request grant covers both capsules and QUIC DATAGRAM frames.
	// Only the latter require transport negotiation (RFC 9297 §3.5).
	if mode == wtConnect {
		s.c.parent = s
	}
	s.datagrams = mode == wtConnect || mode == proxyConnect ||
		h.protocol != "" && slices.Contains(s.c.config.DatagramProtocols, h.protocol)
}

func (s *stream) fieldContext(request bool) fieldContext {
	switch {
	case request:
		return requestFields
	case s.head:
		return headResponse
	case s.connect == noConnect:
		return responseFields
	case s.connect == rawConnect && !s.c.config.Server:
		return receivedRawConnect
	default:
		return connectResponse
	}
}

func (s *stream) encode(fields []Field, h section, c *Conn) error {
	if h.size > c.peer.MaxFields {
		return ErrLimit
	}
	n := qpack.Encode(s.tx.buf[:], fields)
	if n == 0 {
		return ErrLimit
	}
	s.tx.begin(wire.Headers, s.tx.buf[:n], nil, nil)
	return nil
}

func (x Exchange) canSend() error {
	if !x.live() || x.s.txDone || x.s.stop != nil {
		return ErrClosed
	}
	if x.s.tx.busy {
		return iox.ErrWouldBlock
	}
	return nil
}

// Headers queues an informational or final server response, or trailers
// from either role. Include a field in trailers only if its definition
// permits that use (RFC 9110 §6.5.1). Fields are copied before return.
// Retry a busy direction from its current Result.
func (x Exchange) Headers(fields []Field, done Result) error {
	if err := x.canSend(); err != nil {
		return err
	}
	s := x.s
	if s.tunnel || s.connect == wtConnect && !s.c.config.Server {
		return ErrState
	}
	if s.connect == wtConnect && s.cancelIfReset() {
		return ErrClosed
	}
	next := s.out
	h, code := next.headers(fields, s.fieldContext(!s.c.config.Server))
	if code != 0 {
		return code.asError()
	}
	// RFC 9297 §3.4 permits this field only on 2xx responses in HTTP/3.
	if h.hasCapsuleProtocol && h.status/100 != 2 {
		return MessageError
	}
	if code := h.checkCapsules(s.connect.capsules()); code != 0 {
		return code.asError()
	}
	if s.connect == wtConnect && h.status/100 == 2 && !s.c.acceptsProtocol(fields) {
		return ErrState
	}
	if err := s.encode(fields, h, s.c); err != nil {
		return err
	}
	s.out = next
	if s.connect != noConnect && h.status/100 == 2 {
		s.accepting = true
	} else if h.status >= 300 {
		switch s.connect {
		case wtConnect:
			s.refuseSession(wtHandlerRefused)
		case capsuleConnect, proxyConnect:
			s.resume(waitConnect)
		}
	}
	s.tx.done = done
	s.startWrite()
	return nil
}

// Send borrows data through done, or until connection close if done is nil.
// A nil return transfers retry responsibility to zh3. On refusal no bytes
// or callback are retained. For capsule tunnels the caller supplies the
// encoded bytes and sends DATAGRAM capsules only on supporting protocols.
func (x Exchange) Send(data []byte, done Result) error { return x.SendWhen(data, nil, done) }

// SendWhen borrows data like [Exchange.Send]. A nil return queues the send.
// The owner checks allow before the first write and each retry. A nil allow
// permits the write. If allow returns false, zh3 cancels the exchange and
// reports [RequestCancelled] with the number of body bytes already accepted,
// which is zero on the first attempt.
//
// Keep allow pure and call [Exchange.Recheck] on the owner when its inputs change.
func (x Exchange) SendWhen(data []byte, allow cove.Req[Exchange], done Result) error {
	if err := x.canSend(); err != nil {
		return err
	}
	s := x.s
	if s.connect == wtConnect {
		return ErrState
	}
	if code := s.out.data(uint64(len(data))); code != 0 {
		return code.asError()
	}
	s.tx.begin(wire.Data, data, allow, done)
	s.startWrite()
	return nil
}

// Finish queues FIN after final headers and any required body bytes.
func (x Exchange) Finish(done Result) error {
	if err := x.canSend(); err != nil {
		return err
	}
	s := x.s
	if s.connect == wtConnect {
		return ErrState
	}
	if !s.out.complete() {
		return MessageError
	}
	s.tx.busy, s.tx.fin, s.tx.done = true, true, done
	s.startWrite()
	return nil
}

// Resume restarts a paused consumer without waiting for another packet.
func (x Exchange) Resume() {
	if x.live() {
		x.s.resume(waitConsumer)
	}
}

// Recheck schedules a pending [Exchange.SendWhen] for another check even
// if no packet arrives. It has no effect without a pending condition.
func (x Exchange) Recheck() {
	if x.live() && x.s.tx.allow != nil {
		x.s.startWrite()
	}
}

// Cancel stops both directions, including further datagram delivery.
// Any admitted command still receives one result.
func (x Exchange) Cancel() {
	if x.live() {
		x.s.cancel(RequestCancelled)
	}
}

// SetDeadline sets the absolute exchange expiry. Zero clears a pending deadline.
// A deadline already due cancels the exchange immediately. Outstanding results
// report context.DeadlineExceeded after the current callback returns.
func (x Exchange) SetDeadline(t time.Time) {
	if !x.live() {
		return
	}
	if alreadyDue(t) {
		x.s.cancel(context.DeadlineExceeded)
		return
	}
	x.s.deadline = t
	x.s.c.track(t)
	x.s.c.mark()
}

func (s *stream) cancel(err error) {
	if s.cause == nil {
		s.cause = err
		// A canceled CONNECT cannot publish a session. Release its slot
		// before the next admission, keeping callbacks on the queued visit.
		if s.c.parent == s && !s.accepted {
			s.releaseSession(err, 0, "")
		}
		s.mark()
	}
}

func (s *stream) expire(now time.Time) {
	if !s.deadline.IsZero() && !now.Before(s.deadline) {
		if s.kind == association || s.kind == early {
			s.cancel(Code(wt.Rejected))
		} else {
			s.cancel(context.DeadlineExceeded)
		}
	}
}

func (s *stream) end(err error) {
	if s.rxDone {
		return
	}
	s.rxDone = true
	if s.kind == child {
		if fn := s.c.config.WebTransport.OnEnd; fn != nil {
			fn(s.childHandle(), childError(err))
		}
	}
	if s.connect == wtConnect {
		s.releaseSession(err, 0, "")
		s.cancelConnectReply()
	}
	if s.kind != request || s.c.config.Server && (!s.in.hasFinalHeaders() || s.connect == wtPolicyRefused) {
		return
	}
	if fn := s.c.config.OnEnd; fn != nil {
		fn(s.exchange(), err)
	}
}

func (s *stream) shutdown(err error) {
	if s.cause != nil {
		err = s.cause
	}
	code, ok := err.(Code)
	if !ok || code == RequestRejected && !s.c.config.Server {
		code = RequestCancelled
	}
	if s.c.cause == nil {
		// A reset before admission rules out CONNECT without installing a parent.
		if s.c.config.WebTransport != nil && s.id&3 == 0 && s.unclassifiedRequest() {
			s.c.discardPending(s.id)
		}
		if !s.rxDone {
			_ = s.reader.StopRead(uint64(code))
		}
		if !s.txDone && s.stop == nil {
			if w, e := s.c.f.StreamWriter(s.id); e == nil {
				// A session can end before attach protects the empty reply
				// prefix required for RESET_STREAM_AT (WebTransport §4.4).
				if s.kind == early && code == Code(wt.Gone) {
					_ = w.RequireReliablePrefix(0)
				}
				_ = w.ResetWrite(uint64(code))
			}
		}
	}
	// A parent can retire between Reset or Stop and this stream's next
	// visit. Each direction keeps the result it already accepted.
	txErr, rxErr := err, err
	if s.kind == child {
		if s.stop != nil {
			txErr = s.stop
		}
		if s.stopRead != nil {
			rxErr = s.stopRead
		}
	}
	s.txDone = true
	s.complete(txErr)
	s.end(rxErr)
}

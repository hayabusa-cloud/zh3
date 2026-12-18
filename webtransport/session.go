// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

// Package webtransport exposes single-session WebTransport over HTTP/3
// draft 17. All operations and callbacks run on the HTTP connection owner.
package webtransport

import "code.hybscloud.com/zh3/internal/wt"

// Session is published after a successful CONNECT. Use Open(false) for
// a bidirectional stream or Open(true) for a send-only stream. Datagram
// copies on admission. Drain is advisory. Close sends a close capsule and FIN.
type Session = wt.Session

// Stream carries unframed bytes. Send borrows its input through the result
// callback. With a nil callback, keep the input immutable until connection
// close. Finish closes one direction. Reset and Stop take 32-bit codes.
// Once Reset succeeds, further sends and resets return zh3.ErrClosed.
type Stream = wt.Stream

// Result runs once per admitted stream command. The count excludes the
// association. On refusal, the caller retains the input and retry.
type Result = wt.Result

// ResetError carries the application code of a local or peer reset or stop.
// A successful Reset sets the pending send result. A successful Stop sets
// the receive result reported by OnEnd. Each direction keeps its own code
// if the session or connection closes before the callback runs.
type ResetError = wt.ResetError

// Handler enables one session per connection. Set Allow on the server and
// send a 2xx response from the HTTP header callback to accept a permitted
// request. Use status 200 without Content-Type or Content-Length for
// acceptance. A rejection can carry an HTTP response body. The server
// discards optimistic request data on rejection.
type Handler struct {
	// Allow checks the request path and Origin, including a missing Origin.
	// Both strings are borrowed for the call. Returning false or leaving
	// Allow nil sends HTTP 403 without publishing a server exchange.
	Allow func(path, origin string) bool
	// Protocol requires a specific application protocol when set. Put
	// the quoted token in both wt-available-protocols and wt-protocol.
	// With an empty Protocol, the server may omit wt-protocol or select
	// one string from the client's offer.
	Protocol string
	// OnSession publishes a usable session after CONNECT succeeds. The server
	// can use it once the complete response headers are accepted locally.
	// If the peer has already stopped the client's CONNECT writer, a valid
	// 2xx ends the exchange with the stop code without publishing a session.
	// The client can still read a non-2xx HTTP response.
	OnSession func(Session)
	// OnStream introduces a peer-created stream after association.
	// Calling Stop here discards buffered input before the first OnData.
	OnStream func(Session, Stream)
	// OnStreamAvailable signals a retry after Open returned iox.ErrWouldBlock.
	// Pass the same boolean to Open. Repeated blocked opens of one type
	// share a single wait and retain its place among eligible requests
	// and stream opens. The callback reserves no stream.
	OnStreamAvailable func(Session, bool)
	// OnControlReady permits retry after Drain or Close reported
	// ErrWouldBlock. A terminal OnClose ends the wait.
	OnControlReady func(Session)
	// OnStop reports loss of the send direction after peer STOP_SENDING.
	OnStop func(Stream, error)
	// OnData borrows one contiguous span. A short count pauses until Resume.
	OnData func(Stream, []byte) int
	// OnEnd reports completion of a receive direction, including resets.
	OnEnd func(Stream, error)
	// OnDatagram borrows one complete message for the duration of the call.
	// It receives QUIC DATAGRAM payloads and DATAGRAM capsules on CONNECT.
	// Capsules larger than 8 KiB are discarded.
	OnDatagram func(Session, []byte)
	// OnDrain reports a WT_DRAIN_SESSION capsule for this session.
	// Handle connection-wide shutdown in zh3.Config.OnGoAway as well.
	OnDrain func(Session)
	// OnClose reports the peer close code and a borrowed UTF-8 reason.
	// A clean FIN without a close capsule reports zero and an empty reason.
	// If the peer stops reading CONNECT with WT_SESSION_GONE, new sends
	// fail immediately. OnClose still waits for the capsule, receive end
	// or cancellation. Both the session and its CONNECT exchange have
	// stopped accepting datagrams when this callback runs.
	OnClose func(Session, uint32, string, error)
}

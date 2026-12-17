// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wt

// Owner implements the operations of a single authenticated connection.
// Stream IDs never repeat on that connection.
type Owner interface {
	OpenChild(session uint64, uni bool) (Stream, error)
	SendChild(id uint64, p []byte, fin bool, done Result) error
	ResetChild(id uint64, code uint32, stop bool) error
	ResumeChild(id uint64)
	Capsule(session uint64, close bool, code uint32, msg string) error
	TryDatagram(session uint64, p []byte) error
}

// Session denotes an accepted CONNECT. Its ID is the full request stream ID.
type Session struct {
	owner Owner
	id    uint64
}

func NewSession(o Owner, id uint64) Session { return Session{o, id} }
func (s Session) ID() uint64                { return s.id }

// Open opens a bidirectional stream, or a send-only stream if uni is true.
// On success the association is already committed and protected against reset.
func (s Session) Open(uni bool) (Stream, error) { return s.owner.OpenChild(s.id, uni) }

// Datagram attempts one send. The caller may reuse p immediately.
func (s Session) Datagram(p []byte) error { return s.owner.TryDatagram(s.id, p) }

// Drain asks the peer to wind down while existing operations continue.
func (s Session) Drain() error { return s.owner.Capsule(s.id, false, 0, "") }

// Close sends a close capsule and FIN. The reason must be valid UTF-8
// with at most 1024 bytes. Success ends admission of new streams and
// datagrams immediately. ErrWouldBlock leaves the session open.
func (s Session) Close(code uint32, reason string) error {
	return s.owner.Capsule(s.id, true, code, reason)
}

// Stream is a raw WebTransport data stream. Only its initiator sends the association.
type Stream struct {
	owner Owner
	id    uint64
}

func NewStream(o Owner, id uint64) Stream { return Stream{o, id} }
func (s Stream) ID() uint64               { return s.id }
func (s Stream) Unidirectional() bool     { return s.id&2 != 0 }

// Result reports the cumulative accepted application bytes of one command.
type Result func(Stream, int, error)

// Send borrows p through done. Refusal leaves retry with the caller.
func (s Stream) Send(p []byte, done Result) error { return s.owner.SendChild(s.id, p, false, done) }

// Finish requests FIN after the previous send result.
func (s Stream) Finish(done Result) error { return s.owner.SendChild(s.id, nil, true, done) }

// Reset interrupts the send direction, preserving its association.
// On success a pending send reports its accepted byte count and ResetError(code).
func (s Stream) Reset(code uint32) error { return s.owner.ResetChild(s.id, code, false) }

// Stop discards unread data and asks the peer to stop sending. On success
// no further OnData calls follow. OnEnd reports ResetError(code).
func (s Stream) Stop(code uint32) error { return s.owner.ResetChild(s.id, code, true) }

// Resume re-enables delivery after a short consumer count.
func (s Stream) Resume() { s.owner.ResumeChild(s.id) }

// ResetError carries the application code of a local or peer reset or stop.
type ResetError uint32

func (ResetError) Error() string { return "webtransport: stream reset" }

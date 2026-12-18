// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire

import (
	"strconv"
	"strings"
	"unsafe"

	q "code.hybscloud.com/zqic"
)

// Only u and i need values. Walk the enclosing Structured Fields grammar
// without allocating a dictionary or decoding unrelated values into objects.
func ParsePriority(data []byte) (Priority, bool) {
	// Borrow the frame only during parsing. The result contains two
	// scalars and retains no view of the control stream's storage.
	return MergePriority(DefaultPriority(), unsafe.String(unsafe.SliceData(data), len(data)))
}

// MergePriority parses a further field line of the same dictionary.
// Invalid syntax discards the whole field, including earlier lines.
func MergePriority(p Priority, data string) (Priority, bool) {
	f := structuredField{data: strings.TrimLeft(data, " ")}
	for f.pos < len(f.data) {
		key := f.key()
		if len(key) == 0 {
			return DefaultPriority(), false
		}
		var value string // an implicit dictionary member is Boolean true
		if f.take('=') {
			start := f.pos
			if !f.member() {
				return DefaultPriority(), false
			}
			value = f.data[start:f.pos]
		}
		if !f.params() {
			return DefaultPriority(), false
		}
		switch key {
		case "u":
			p.Urgency = DefaultPriority().Urgency
			if len(value) > 0 && (digit(value[0]) || value[0] == '-') && strings.IndexByte(value, '.') < 0 {
				// bare() already checked the integer syntax and its 15-digit bound.
				u, _ := strconv.ParseInt(value, 10, 64)
				if 0 <= u && u <= 7 {
					p.Urgency = uint8(u)
				}
			}
		case "i":
			p.Incremental = value == "" || value == "?1"
		}
		f.skipOWS()
		if f.pos == len(f.data) {
			break
		}
		if !f.take(',') {
			return DefaultPriority(), false
		}
		f.skipOWS()
		if f.pos == len(f.data) {
			return DefaultPriority(), false
		}
	}
	return p, true
}

const (
	UpdateRequest = 0xf0700
	UpdatePush    = 0xf0701
)

// Priority is the urgency and incremental preference from RFC 9218.
type Priority struct {
	Urgency     uint8
	Incremental bool
}

func DefaultPriority() Priority { return Priority{Urgency: 3} }

// PriorityHint records a request target independently of the last usable
// priority. A malformed value still identifies a stream (RFC 9218 §7.2).
type PriorityHint struct {
	Priority
	Targeted, Updated bool
}

func (h *PriorityHint) Apply(p Priority, valid bool) {
	h.Targeted = true
	if valid {
		h.Priority, h.Updated = p, true
	}
}

// RequestWindow tracks client bidirectional IDs that can still arrive and
// their optional priority hints. The zero value disables tracking.
type RequestWindow struct {
	slots []requestSlot
	next  q.StreamID
}

type requestSlot struct {
	id   q.StreamID
	hint PriorityHint

	// A bucket head belongs to the array position. Only the next link
	// follows the stream ID. Links use one-based indices, with zero for nil.
	head, next uint16
}

// NewRequestWindow uses the fixed QUIC stream window. The binding limits
// n to 4096, so all one-based links fit in uint16.
func NewRequestWindow(n int) RequestWindow {
	w := RequestWindow{slots: make([]requestSlot, n)}
	for i := range w.slots {
		w.slots[i] = requestSlot{id: w.next, head: uint16(i + 1)}
		w.next += 4
	}
	return w
}

func (w *RequestWindow) bucket(id q.StreamID) *uint16 {
	return &w.slots[(id>>2)%q.StreamID(len(w.slots))].head
}

// Delayed IDs can share a bucket with later IDs one or more windows away.
// Return the link to the matching slot so Bind can unlink it in one pass.
func (w *RequestWindow) find(id q.StreamID) *uint16 {
	if id >= w.next || id&3 != 0 {
		return nil
	}
	for link := w.bucket(id); *link != 0; {
		s := &w.slots[*link-1]
		if s.id == id {
			return link
		}
		link = &s.next
	}
	return nil
}

// Bound reports whether this ID has been introduced, even after retirement.
// A delayed lower ID retains its slot until it arrives.
func (w *RequestWindow) Bound(id q.StreamID) bool {
	return id&3 == 0 && id < w.next && w.find(id) == nil
}

// Pending borrows the hint until Bind. A miss leaves live-stream lookup to the caller.
func (w *RequestWindow) Pending(id q.StreamID) *PriorityHint {
	link := w.find(id)
	if link == nil {
		return nil
	}
	return &w.slots[*link-1].hint
}

// Bind replaces only this ID with the next one QUIC can make available.
func (w *RequestWindow) Bind(id q.StreamID) PriorityHint {
	link := w.find(id)
	if link == nil {
		return PriorityHint{Priority: DefaultPriority()}
	}
	i := *link
	s := &w.slots[i-1]
	*link = s.next
	head := w.bucket(w.next)
	s.id, s.next = w.next, *head
	*head = i
	w.next += 4
	h := s.hint
	s.hint = PriorityHint{}
	if !h.Updated {
		h.Priority = DefaultPriority()
	}
	return h
}

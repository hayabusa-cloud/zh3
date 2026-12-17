// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire

import (
	"strconv"
	"strings"
	"unsafe"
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

// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire

// BodyLength counts bytes still required by a fixed-length HTTP message.
// Each admitted DATA frame consumes its entire length once.
type BodyLength uint64

func (r BodyLength) Observe() uint64 { return uint64(r) }
func (r BodyLength) Step(n uint64) BodyLength {
	if n > uint64(r) {
		return r
	}
	return r - BodyLength(n)
}

// Cursor contains the copyable history of one framed offer. Zero Header
// counts raw stream bytes. Ownership of buffers stays with the caller.
type Cursor struct{ Offset, Header int }

func (r Cursor) Observe() int { return max(0, r.Offset-r.Header) }
func (r Cursor) Step(n int) Cursor {
	if n > 0 {
		r.Offset += n
	}
	return r
}

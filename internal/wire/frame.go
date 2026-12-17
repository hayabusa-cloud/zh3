// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire

import q "code.hybscloud.com/zqic"

// Number retains only a partial QUIC integer, even across ring wrap.
type Number struct {
	buf [8]byte
	n   int
}

func (v *Number) Empty() bool { return v.n == 0 }
func (v *Number) Take(p []byte) (uint64, int, bool) {
	if len(p) == 0 {
		return 0, 0, false
	}
	if v.n == 0 {
		if x, n := q.ConsumeVarint(p); n != 0 {
			return x, n, true
		}
	}
	total := 8
	if v.n != 0 {
		total = 1 << (v.buf[0] >> 6)
	}
	n := copy(v.buf[v.n:total], p)
	v.n += n
	x, k := q.ConsumeVarint(v.buf[:v.n])
	if k == 0 {
		return 0, n, false
	}
	v.n = 0
	return x, n, true
}

// Frame reads the type and length separately. A WebTransport signal at
// the start of a stream has no HTTP length.
type Frame struct {
	Type, Left uint64
	number     Number
	phase      uint8
}

func (f *Frame) Idle() bool { return f.phase == 0 && f.number.Empty() }
func (f *Frame) Header(p []byte, signal bool) (int, bool) {
	used := 0
	for f.phase < 2 {
		v, n, ok := f.number.Take(p[used:])
		used += n
		if !ok {
			return used, false
		}
		if f.phase == 0 {
			f.Type = v
			if signal && v == 0x41 {
				f.phase = 2
				break
			}
		} else {
			f.Left = v
		}
		f.phase++
	}
	return used, true
}

func (f *Frame) Advance(n int) bool {
	f.Left -= uint64(n)
	if f.Left != 0 {
		return false
	}
	f.phase = 0
	return true
}

func AppendHeader(dst []byte, kind uint64, n int) []byte {
	dst = q.AppendVarint(dst, kind)
	return q.AppendVarint(dst, uint64(n))
}

const (
	Data          = 0
	Headers       = 1
	SettingsFrame = 4
	GoAway        = 7
)

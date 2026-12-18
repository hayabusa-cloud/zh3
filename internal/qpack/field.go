// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package qpack

import (
	"errors"
	"unsafe"
)

var (
	ErrEncoding = errors.New("qpack: invalid field section")
	ErrSize     = errors.New("qpack: field section too large")
)

// Field holds a name and value. Decoded fields borrow the supplied storage.
type Field struct{ Name, Value string }

func number(p []byte, bits uint) (uint64, int) {
	if len(p) == 0 {
		return 0, 0
	}
	mask := byte(1<<bits - 1)
	v := uint64(p[0] & mask)
	if v < uint64(mask) {
		return v, 1
	}
	for i, b := range p[1:] {
		if i >= 9 {
			return 0, 0
		}
		v += uint64(b&127) << (i * 7)
		if v >= 1<<62 {
			return 0, 0
		}
		if b < 128 {
			return v, i + 2
		}
	}
	return 0, 0
}

// A zero-sized table forbids every dynamic index. Accept a positive
// Delta Base with zero Required Insert Count as specified in RFC 9204.
func Decode(p []byte, out []Field, storage []byte, limit int) (int, error) {
	r, k := number(p, 8)
	if k == 0 || r != 0 || len(p) <= k || p[k]&128 != 0 {
		return 0, ErrEncoding
	}
	_, n := number(p[k:], 7)
	if n == 0 {
		return 0, ErrEncoding
	}
	p = p[k+n:]
	count := 0
	for len(p) > 0 {
		var f Field
		var err error
		switch {
		case p[0]&0xc0 == 0xc0:
			id, n := number(p, 6)
			if n == 0 || id >= uint64(len(static)) {
				return 0, ErrEncoding
			}
			f = static[id]
			p = p[n:]
		case p[0]&0xd0 == 0x50 || p[0]&0xe0 == 0x20:
			if p[0]&0x40 != 0 {
				id, n := number(p, 4)
				if n == 0 || id >= uint64(len(static)) {
					return 0, ErrEncoding
				}
				f.Name = static[id].Name
				p = p[n:]
			} else {
				f.Name, p, storage, err = literal(p, storage, 3)
				if err != nil {
					return 0, err
				}
			}
			f.Value, p, storage, err = literal(p, storage, 7)
			if err != nil {
				return 0, err
			}
		default:
			return 0, ErrEncoding
		}
		limit -= 32 + len(f.Name) + len(f.Value)
		if count == len(out) || limit < 0 {
			return 0, ErrSize
		}
		out[count] = f
		count++
	}
	return count, nil
}

func literal(p, storage []byte, bits uint) (string, []byte, []byte, error) {
	l, n := number(p, bits)
	if n == 0 || l > uint64(len(p)-n) {
		return "", nil, nil, ErrEncoding
	}
	src := p[n : n+int(l)]
	rest := p[n+int(l):]
	if p[0]&(1<<bits) != 0 {
		n, err := huffman(storage, src)
		if err != nil {
			return "", nil, nil, err
		}
		src, storage = storage[:n], storage[n:]
	}
	// The decoder's owner keeps both arenas read-only for the entire
	// callback, clears the field slots, then reuses their backing memory.
	return unsafe.String(unsafe.SliceData(src), len(src)), rest, storage, nil
}

type output struct {
	dst []byte
	n   int
}

func (w *output) put(b byte) {
	if w.dst != nil {
		w.dst[w.n] = b
	}
	w.n++
}

func (w *output) integer(prefix byte, bits uint, v int) {
	mask := 1<<bits - 1
	if v < mask {
		w.put(prefix | byte(v))
		return
	}
	w.put(prefix | byte(mask))
	v -= mask
	for v >= 128 {
		w.put(byte(v) | 128)
		v >>= 7
	}
	w.put(byte(v))
}

func (w *output) str(prefix byte, bits uint, s string) {
	w.integer(prefix, bits, len(s))
	if w.dst != nil {
		copy(w.dst[w.n:], s)
	}
	w.n += len(s)
}

func (w *output) encode(fields []Field) {
	w.put(0)
	w.put(0)
	for _, f := range fields {
		index, exact := lookup(f)
		if exact {
			w.integer(0xc0, 6, index)
			continue
		}
		if index >= 0 {
			w.integer(0x50, 4, index)
		} else {
			w.str(0x20, 3, f.Name)
		}
		w.str(0, 7, f.Value)
	}
}

// A literal needs at most two ten-byte prefixed integers in addition
// to its name and value. Only tight buffers need an exact sizing pass.
func fits(size int, fields []Field) bool {
	left := size - 2 // Required Insert Count and Delta Base
	for _, f := range fields {
		left -= len(f.Name) + len(f.Value) + 20
		if left < 0 {
			var w output
			w.encode(fields)
			return w.n <= size
		}
	}
	return left >= 0
}

// Encode leaves dst unchanged if the whole field section does not fit.
func Encode(dst []byte, fields []Field) int {
	if !fits(len(dst), fields) {
		return 0
	}
	w := output{dst: dst}
	w.encode(fields)
	return w.n
}

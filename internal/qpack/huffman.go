// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package qpack

// Code lengths in symbol order from RFC 7541, Appendix B.
var lengths = [...]uint8{
	13, 23, 28, 28, 28, 28, 28, 28, 28, 24, 30, 28, 28, 30, 28, 28,
	28, 28, 28, 28, 28, 28, 30, 28, 28, 28, 28, 28, 28, 28, 28, 28,
	6, 10, 10, 12, 13, 6, 8, 11, 10, 10, 8, 11, 8, 6, 6, 6,
	5, 5, 5, 6, 6, 6, 6, 6, 6, 6, 7, 8, 15, 6, 12, 10,
	13, 6, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7,
	7, 7, 7, 7, 7, 7, 7, 7, 8, 7, 8, 13, 19, 13, 14, 6,
	15, 5, 6, 5, 6, 5, 6, 6, 6, 5, 7, 7, 6, 6, 6, 5,
	6, 7, 6, 5, 5, 6, 7, 7, 7, 7, 7, 15, 11, 14, 13, 28,
	20, 22, 20, 20, 22, 22, 22, 23, 22, 23, 23, 23, 23, 23, 24, 23,
	24, 24, 22, 23, 24, 23, 23, 23, 23, 21, 22, 23, 22, 23, 23, 24,
	22, 21, 20, 22, 22, 23, 23, 21, 23, 22, 22, 24, 21, 22, 23, 23,
	21, 21, 22, 21, 23, 22, 23, 23, 20, 22, 22, 22, 23, 22, 22, 23,
	26, 26, 20, 19, 22, 23, 22, 25, 26, 26, 26, 27, 27, 26, 24, 25,
	19, 21, 26, 27, 27, 26, 27, 24, 21, 21, 26, 26, 28, 27, 27, 27,
	20, 24, 20, 21, 22, 21, 21, 23, 22, 22, 25, 25, 24, 24, 26, 23,
	26, 27, 26, 26, 27, 27, 27, 27, 27, 28, 27, 27, 27, 27, 27, 26,
	30,
}

// Construct a binary decoder once from the canonical code lengths.
var tree = func() (t [513][2]int16) {
	var code uint32
	next := 1
	for width := 1; width <= 30; width++ {
		code <<= 1
		for sym, n := range lengths {
			if int(n) != width {
				continue
			}
			node := 0
			for shift := width - 1; shift > 0; shift-- {
				edge := &t[node][code>>shift&1]
				if *edge == 0 {
					*edge = int16(next)
					next++
				}
				node = int(*edge)
			}
			t[node][code&1] = int16(^sym)
			code++
		}
	}
	return t
}()

func huffman(dst, src []byte) (int, error) {
	node, n, bits, tail := int16(0), 0, 0, 0
	for _, v := range src {
		for i := 7; i >= 0; i-- {
			bit := v >> i & 1
			node = tree[node][bit]
			bits++
			tail = tail<<1 | int(bit)
			if node >= 0 {
				continue
			}
			if ^node == 256 {
				return 0, ErrEncoding
			}
			if n == len(dst) {
				return 0, ErrSize
			}
			dst[n] = byte(^node)
			n++
			node, bits, tail = 0, 0, 0
		}
	}
	if bits > 7 || tail != 1<<bits-1 {
		return 0, ErrEncoding
	}
	return n, nil
}

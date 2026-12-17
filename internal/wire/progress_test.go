// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire_test

import (
	"testing"

	"code.hybscloud.com/tempo"
	"code.hybscloud.com/zh3/internal/wire"
)

var _ tempo.Residual[wire.BodyLength, uint64, uint64] = wire.BodyLength(0)

func TestBodyLength(t *testing.T) {
	for _, n := range []uint64{0, 1, 5, 1 << 62, ^uint64(0)} {
		r := wire.BodyLength(n)
		// Frame boundaries do not affect the remaining count.
		for _, first := range []uint64{0, n / 2, n} {
			left := r.Step(first)
			if left.Observe() != n-first || left.Step(n-first) != r.Step(n) || r.Step(n).Observe() != 0 {
				t.Fatal(n, first, left)
			}
			if first != 0 && left.Step(n) != left {
				t.Fatal("excess DATA consumed bytes", n, left)
			}
		}
	}
}

func TestProgress(t *testing.T) {
	for split := 0; split <= 7; split++ {
		for n := 0; n <= 7-split; n++ {
			r := wire.Cursor{Header: 2}
			after := r.Step(split).Step(n)
			both := tempo.Both(r, wire.Cursor{}).Step(split).Step(n).Observe()
			if both.Left != after.Observe() || both.Right != after.Offset || r.Offset != 0 || after.Offset != split+n || after.Observe() != max(0, split+n-2) {
				t.Fatal(split, n, after)
			}
		}
	}
}

func BenchmarkProgress(b *testing.B) {
	b.Run("direct", func(b *testing.B) {
		for b.Loop() {
			offset := 0
			for _, n := range []int{2, 2, 0, 3} {
				if n > 0 {
					offset += n
				}
			}
			if max(0, offset-2) != 5 {
				b.Fatal(offset)
			}
		}
	})
	b.Run("cursor", func(b *testing.B) {
		for b.Loop() {
			r := wire.Cursor{Header: 2}
			for _, n := range []int{2, 2, 0, 3} {
				r = r.Step(n)
			}
			if r.Observe() != 5 {
				b.Fatal(r)
			}
		}
	})
}

func TestCapsule(t *testing.T) {
	data := []byte{0x68, 0x43, 4, 0, 0, 0, 7, 3, 0}
	for split := 0; split <= len(data); split++ {
		var c wire.Capsule
		n, used := 0, 0
		for _, p := range [][]byte{data[:split], data[split:]} {
			for len(p) != 0 {
				k, part, done := c.Take(p)
				if k == 0 {
					t.Fatal(split)
				}
				p = p[k:]
				used += len(part)
				if done {
					n++
				}
			}
		}
		if n != 2 || used != 4 || !c.Idle() {
			t.Fatal(split, n, used)
		}
	}
}

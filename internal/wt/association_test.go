// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wt_test

import (
	"bytes"
	"testing"

	"code.hybscloud.com/zh3/internal/wt"
)

func TestAssociation(t *testing.T) {
	for _, uni := range []bool{false, true} {
		v := byte(0x41)
		if uni {
			v = 0x54
		}
		if p := wt.Prefix(nil, 256, uni); !bytes.Equal(p, []byte{0x40, v, 0x41, 0}) {
			t.Fatal(p)
		}
	}
	for _, code := range []uint32{0, 1, 29, 30, 31, 61, 65535, ^uint32(0)} {
		if n, ok := wt.Unmap(wt.Map(code)); !ok || n != code {
			t.Fatal(code, n)
		}
	}
	for _, n := range []uint64{0, wt.Map(30) - 1, wt.Map(^uint32(0)) + 1} {
		if _, ok := wt.Unmap(n); ok {
			t.Fatal(n)
		}
	}
}

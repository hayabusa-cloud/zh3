// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package qpack_test

import (
	"testing"

	"code.hybscloud.com/zh3/internal/qpack"
)

func BenchmarkStaticQPACK(b *testing.B) {
	fields := []qpack.Field{{Name: ":method", Value: "GET"}, {Name: ":scheme", Value: "https"}, {Name: ":authority", Value: "peer.test"}, {Name: ":path", Value: "/ready"}}
	var buf, arena [512]byte
	var out [8]qpack.Field
	for b.Loop() {
		n := qpack.Encode(buf[:], fields)
		k, err := qpack.Decode(buf[:n], out[:], arena[:], 512)
		if err != nil || k != 4 {
			b.Fatal(k, err)
		}
		clear(out[:k])
	}
}

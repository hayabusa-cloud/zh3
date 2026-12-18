// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package qpack_test

import (
	"slices"
	"strings"
	"testing"

	"code.hybscloud.com/zh3/internal/qpack"
	q "code.hybscloud.com/zqic"
)

func TestStaticQPACK(t *testing.T) {
	// HPACK Appendix C, www.example.com, with a static :authority name.
	sample := []byte{0, 0, 0xd1, 0x50, 0x8c, 0xf1, 0xe3, 0xc2, 0xe5, 0xf2, 0x3a, 0x6b, 0xa0, 0xab, 0x90, 0xf4, 0xff}
	var out [5]qpack.Field
	var arena [256]byte
	n, e := qpack.Decode(sample, out[:], arena[:], 256)
	if e != nil || n != 2 || out[0].Value != "GET" || out[1].Value != "www.example.com" {
		t.Fatal(out, e)
	}
	for _, p := range [][]byte{nil, {0}, {1, 0}, {0, 128}, {0, 0, 128}, {0, 0, 0x40}, {0, 0, 0x10}, {0, 0, 0}, {0, 0, 0x50, 129, 255}, {0, 0, 0x50, 129, 0}, {0, 0, 0x50, 132, 255, 255, 255, 255}, {0, 0, 0xff, 36}, {0, 0, 0x50, 3, 1}} {
		if _, e = qpack.Decode(p, out[:], arena[:], 256); e == nil {
			t.Fatalf("%x", p)
		}
	}
	want := []qpack.Field{{":method", "GET"}, {":authority", "peer.test"}, {"x-custom", "value"}, {"user-agent", "test"}}
	checkEncoding(t, want...)
	var b [256]byte
	n = qpack.Encode(b[:], want)
	count, e := qpack.Decode(b[:n], out[:], arena[:], 256)
	if e != nil || !slices.Equal(out[:count], want) {
		t.Fatal(out, e)
	}
	if a := testing.AllocsPerRun(500, func() { qpack.Decode(sample, out[:], arena[:], 256); qpack.Encode(b[:], want) }); a != 0 {
		t.Fatal(a)
	}
}

func TestStaticReferences(t *testing.T) {
	checkEncoding(t)                // Only the two-byte section prefix.
	checkEncoding(t, qpack.Field{}) // HTTP validates names separately.
	for i := range 99 {
		entry, ok := q.QpackStaticGet(i)
		if !ok {
			t.Fatal(i)
		}
		checkEncoding(t, qpack.Field(entry))
		checkEncoding(t, qpack.Field{Name: entry.Name, Value: "unlisted"})
	}
}

func checkEncoding(t *testing.T, fields ...qpack.Field) {
	t.Helper()
	var input []q.QpackEntry
	for _, f := range fields {
		input = append(input, q.QpackEntry(f))
	}
	var blank [256]byte
	for i := range blank {
		blank[i] = 0xff
	}
	want := blank
	n := q.NewQpackEncoder(0).EncodeFieldSection(want[:], input)
	for _, size := range [...]int{len(blank), n} {
		got := blank
		if k := qpack.Encode(got[:size], fields); k != n || got != want {
			t.Fatalf("%q in %d bytes: got %x, want %x", fields, size, got[:k], want[:n])
		}
	}
	for size := range n {
		got := blank
		if qpack.Encode(got[:size], fields) != 0 || got != blank {
			t.Fatalf("%q: modified short buffer of %d bytes", fields, size)
		}
	}
}

func TestFieldLimits(t *testing.T) {
	var f [1]qpack.Field
	var dst [512]byte
	// Prefix integers must terminate and stay within 62 bits. A literal
	// may reference only a static name that exists in the table.
	for _, p := range [][]byte{
		{0, 127}, {0, 0, 0x5f, 84}, {0, 0, 0x21},
		{0, 0, 0xff, 128, 128, 128, 128, 128, 128, 128, 128, 64},
		{0, 0, 0xff, 128, 128, 128, 128, 128, 128, 128, 128, 128, 0},
	} {
		if _, e := qpack.Decode(p, f[:], dst[:], 8192); e != qpack.ErrEncoding {
			t.Fatalf("%x returned %v", p, e)
		}
	}
	// A single Huffman 'a' needs one byte of decoder storage. A static
	// entry still counts toward the decoded field section limit.
	for _, p := range [][]byte{{0, 0, 0x50, 0x81, 0x1f}, {0, 0, 0xd1}} {
		if _, e := qpack.Decode(p, f[:], nil, 32); e != qpack.ErrSize {
			t.Fatalf("%x returned %v", p, e)
		}
	}
	for _, length := range []int{126, 127, 128, 254, 255, 256} {
		want := qpack.Field{Name: "x-test", Value: strings.Repeat("a", length)}
		n := qpack.Encode(dst[:], []qpack.Field{want})
		if k, e := qpack.Decode(dst[:n], f[:], nil, 32+len(want.Name)+length); k != 1 || e != nil || f[0] != want {
			t.Fatal(length, k, e)
		}
		clear(f[:])
	}
}

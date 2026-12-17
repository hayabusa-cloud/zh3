// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire_test

import (
	"testing"

	"code.hybscloud.com/zh3/internal/wire"
	q "code.hybscloud.com/zqic"
)

func TestFrameSplits(t *testing.T) {
	for _, vec := range [][]byte{{0, 5}, {0x40, 0, 0x80, 0, 0, 5}, {0xc0, 0, 0, 0, 0, 0, 0, 0, 5}} {
		for i := 0; i <= len(vec); i++ {
			var f wire.Frame
			n, ok := f.Header(vec[:i], false)
			if n != i || ok != (i == len(vec)) {
				t.Fatal(i, n, ok)
			}
			n, ok = f.Header(vec[i:], false)
			if n+i != len(vec) || !ok || f.Type != 0 || f.Left != 5 || f.Advance(2) || !f.Advance(3) || !f.Idle() {
				t.Fatal(i, n, f)
			}
		}
	}
	for _, n := range []int{0, 63, 64, 16383, 16384, 1 << 30} {
		header := wire.AppendHeader(nil, wire.Data, n)
		var f wire.Frame
		for i := range header {
			if k, ok := f.Header(header[i:i+1], false); k != 1 || ok != (i+1 == len(header)) {
				t.Fatal(n, i, k, ok)
			}
		}
		if f.Left != uint64(n) || !f.Advance(n) || !f.Idle() {
			t.Fatal(n, f)
		}
	}
	var f wire.Frame
	if n, ok := f.Header([]byte{0x40, 0x41, 0x01}, true); n != 2 || !ok {
		t.Fatal(n, ok)
	}
}

func TestSettings(t *testing.T) {
	s := wire.Settings{Connect: true, Datagram: true, WebTransport: true, MaxFields: 2048}
	if got, status := wire.ParseSettings(s.Append(nil)); status != wire.SettingsOK || got != s {
		t.Fatal(got, status)
	}
	for _, b := range [][]byte{{6}, {6, 64}, {0x40}, {8, 1, 0x40}, {8, 1, 0x40, 64, 0x80}} {
		if got, status := wire.ParseSettings(b); status != wire.SettingsTruncated || got != (wire.Settings{}) {
			t.Fatalf("%x returned %v, %v", b, got, status)
		}
	}
	wt := append(q.AppendVarint(nil, wire.WebTransport), 0)
	for _, b := range [][]byte{
		{8, 1, 8, 0}, {2, 0}, {8, 2}, {0x33, 4}, {7, 2, 7, 0}, make([]byte, 130),
		{6, 1, 0x40, 6, 2}, // same identifier, different varint lengths
		append(wt, wt...),
	} {
		if got, status := wire.ParseSettings(b); status != wire.SettingsInvalid || got != (wire.Settings{}) {
			t.Fatalf("%x returned %v, %v", b, got, status)
		}
	}
}

func TestSettingsExtensions(t *testing.T) {
	// RFC 9114 section 7.2.4.1 reserves these IDs to exercise unknown settings.
	var p []byte
	for i := range 65 {
		p = q.AppendVarint(p, 0x21+31*uint64(i))
		p = q.AppendVarint(p, uint64(i))
	}
	want := wire.Settings{MaxFields: 2048, Datagram: true, WebTransport: true}
	p = want.Append(p)
	if got, status := wire.ParseSettings(p); status != wire.SettingsOK || got != want {
		t.Fatal(got, status)
	}
	if got, status := wire.ParseSettings(p[:len(p)-1]); status != wire.SettingsTruncated || got != (wire.Settings{}) {
		t.Fatal(got, status)
	}
}

func TestDatagramRoute(t *testing.T) {
	if id, b, ok := wire.SplitDatagram([]byte{0x40, 0x40, 1}); !ok || id != 256 || len(b) != 1 {
		t.Fatal(id, b)
	}
	for _, p := range [][]byte{{}, {64}, {0xd0, 0, 0, 0, 0, 0, 0, 0}} {
		if _, _, ok := wire.SplitDatagram(p); ok {
			t.Fatal(p)
		}
	}
}

func BenchmarkFrame(b *testing.B) {
	for b.Loop() {
		var f wire.Frame
		f.Header([]byte{0x40}, false)
		f.Header([]byte{0, 5}, false)
		f.Advance(5)
	}
}

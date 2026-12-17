// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire_test

import (
	"testing"

	"code.hybscloud.com/zh3/internal/wire"
)

func TestProtocol(t *testing.T) {
	for _, tc := range []struct {
		field               string
		offer, match, valid bool
	}{
		{`"echo"`, false, true, true},
		{`"echo";tag="a,b";v=3;flag`, false, true, true},
		{`"echo";tag="a\",b";v=?0`, false, true, true},
		{`"x,y";label="echo", "echo";id="a;b", "end"`, true, true, true},
		{`"other";param="echo"`, true, false, true},
		{`"e\\cho"`, false, false, true},
		{`"echo", "other"`, false, false, false},
		{`"echo" "other"`, true, false, false},
		{`"echo", abc`, true, false, false},
		{`"echo",`, true, false, false},
		{`"echo";x="bad\q"`, true, false, false},
		{`"echo";p=`, false, false, false},
		{`"echo`, false, false, false},
		{"", true, false, false},
	} {
		var choices wire.Protocols
		var got, valid bool
		if tc.offer {
			got, valid = choices.Offer(tc.field, "echo")
			if len(choices) != 0 {
				t.Fatal("retained a list for a required protocol")
			}
		} else {
			var value string
			value, valid = wire.Protocol(tc.field)
			got = valid && value == "echo"
		}
		if got != tc.match || valid != tc.valid {
			t.Errorf("%q match %t valid %t", tc.field, got, valid)
		}
	}
}

func TestProtocolChoices(t *testing.T) {
	choices := make(wire.Protocols, 0, 64)
	for _, line := range []string{`"a,b";label="other", "x\"y"`, `"", "x\\y";id=1`} {
		if _, valid := choices.Offer(line, ""); !valid {
			t.Fatal(line)
		}
	}
	for _, value := range []string{`"a,b"`, `"x\"y";name="tag"`, `""`, `"x\\y"`} {
		selected, ok := wire.Protocol(value)
		if !ok || !choices.Contains(selected) {
			t.Fatal(value)
		}
	}
	for _, other := range []string{"a", "b", "other", "x", "y", "A,B"} {
		if choices.Contains(other) {
			t.Fatal(other)
		}
	}
	if _, valid := choices.Offer(`"chat", token`, ""); valid || len(choices) != 0 {
		t.Fatal("a malformed field left earlier choices available")
	}
	choices = choices[:0:5]
	if _, valid := choices.Offer(`"echo"`, ""); !valid || !choices.Contains("echo") {
		t.Fatal("exact fit")
	}
	if _, valid := choices.Offer(`""`, ""); valid || len(choices) != 0 || cap(choices) != 5 {
		t.Fatal("exceeded choice storage")
	}
}

func BenchmarkProtocol(b *testing.B) {
	data := `"chat";name="one,two", "echo";q="a;b"`
	var choices wire.Protocols
	b.ReportAllocs()
	for b.Loop() {
		if match, valid := choices.Offer(data, "echo"); !valid || !match {
			b.Fatal(match, valid)
		}
	}
}

func BenchmarkProtocolChoices(b *testing.B) {
	data := `"chat";name="one,two", "echo";q="a;b"`
	choices := make(wire.Protocols, 0, len(data))
	b.ReportAllocs()
	for b.Loop() {
		choices = choices[:0]
		_, valid := choices.Offer(data, "")
		v, ok := wire.Protocol(`"echo";v=1`)
		if !valid || !ok || !choices.Contains(v) {
			b.Fatal("selection failed")
		}
	}
}

func BenchmarkPriorityFields(b *testing.B) {
	data := `u=1, i, label="prefer header, then data"`
	b.ReportAllocs()
	for b.Loop() {
		p, valid := wire.MergePriority(wire.DefaultPriority(), data)
		if !valid || p.Urgency != 1 || !p.Incremental {
			b.Fatal(p, valid)
		}
	}
}

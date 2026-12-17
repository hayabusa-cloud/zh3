// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire_test

import (
	"testing"

	"code.hybscloud.com/zh3/internal/wire"
)

func TestPriorityFields(t *testing.T) {
	cases := []struct {
		input string
		u     uint8
		i     bool
	}{
		{"u=0", 0, false},
		{"u=7, i=?1", 7, true},
		{"u=5, i=?0", 5, false},
		{"u=3", 3, false},
		{"i=?1, u=1", 1, true},
		{"u=5, i", 5, true},
		{"u=10, i;flag", 3, true},
		{"u=5, ext=\"value, u=0\"", 5, false},
		{"u=0007, i=?1;p=\"other, i=?0\"", 7, true},
		{"x=(1;a=2 \"u=2, i=?0\"), u=-0, i", 0, true},
		{"u=2, u=1.5, i, i=1", 3, false},
		{"u=2, i, unknown=:YQ==:, date=@-9, ds=%\"%e2%82%ac, i=?0\"", 2, true},
		{"u=5, x=(1", 3, false},
		{"i, u=1, x=\"bad", 3, false},
		{"i, x=:A:", 3, false},
		{"u=4, x=%\"%ff\"", 3, false},
		{"u=4, x=1234567890123456", 3, false},
		{"u=4, server=One/two:key; name=\"A\\\"B\\\\C\", i", 4, true},
		{"u=4, p=*", 4, false},
		{"u=4, i\t,\tx=:YQ:", 4, true},
		{"u=4, ", 3, false},
		{"u=4;=1", 3, false},
		{"u=4, p=:ab?c:", 3, false},
		{"u=4, p=:YQ", 3, false},
		{"u=4, p=\"bad\\q\"", 3, false},
		{"u=4, p=\"\n\"", 3, false},
		{"u=4, p=%\"%x0\"", 3, false},
		{"u=4, p=%\"%", 3, false},
		{"", 3, false},
	}
	for _, in := range []string{"u=1, U=2", "i u=4", "u=", "i=!"} {
		if p, ok := wire.ParsePriority([]byte(in)); ok || p != wire.DefaultPriority() {
			t.Fatalf("accepted %q as %v", in, p)
		}
	}
	for _, tc := range cases {
		p, _ := wire.ParsePriority([]byte(tc.input))
		if p.Urgency != tc.u || p.Incremental != tc.i {
			t.Errorf("ParsePriority(%q) = {%d, %v}, want {%d, %v}",
				tc.input, p.Urgency, p.Incremental, tc.u, tc.i)
		}
	}
}

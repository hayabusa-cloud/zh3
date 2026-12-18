// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire_test

import (
	"strconv"
	"testing"

	"code.hybscloud.com/zh3/internal/wire"
	q "code.hybscloud.com/zqic"
)

func TestPriorityWindow(t *testing.T) {
	var disabled wire.RequestWindow
	if disabled.Pending(0) != nil {
		t.Fatal("disabled window accepted a hint")
	}
	initial := wire.PriorityHint{Priority: wire.DefaultPriority()}
	if p := disabled.Bind(0); p != initial {
		t.Fatal(p)
	}

	w := wire.NewRequestWindow(1)
	if p := w.Bind(0); p != initial {
		t.Fatal(p)
	}
	want := wire.Priority{Urgency: 1, Incremental: true}
	for _, id := range []q.StreamID{4, 8} {
		if w.Pending(id-4) != nil {
			t.Fatalf("stream %d was already bound", id-4)
		}
		w.Pending(id).Apply(wire.Priority{Urgency: 5}, true)
		w.Pending(id).Apply(want, true)
		if p := w.Bind(id); !p.Updated || p.Priority != want {
			t.Fatalf("stream %d got %v", id, p)
		}
	}
}

func TestPriorityTarget(t *testing.T) {
	for _, early := range []bool{true, false} {
		for _, valid := range []bool{true, false} {
			w := wire.NewRequestWindow(1)
			var live wire.PriorityHint
			h := w.Pending(0)
			if !early {
				live = w.Bind(0)
				h = &live
			}
			want := wire.DefaultPriority()
			if valid {
				h.Apply(wire.ParsePriority([]byte("u=1")))
				want.Urgency = 1
			}
			h.Apply(wire.ParsePriority([]byte("u=")))
			if early {
				live = w.Bind(0)
			}
			if !live.Targeted || live.Updated != valid || live.Priority != want {
				t.Fatalf("early=%t valid=%t got %+v", early, valid, live)
			}
			if next := w.Bind(4); next.Targeted || next.Updated || next.Priority != wire.DefaultPriority() {
				t.Fatal("reused slot inherited priority", next)
			}
		}
	}
}

func TestPriorityWindowCollisions(t *testing.T) {
	w := wire.NewRequestWindow(3)
	// Leave 0, 12 and 24 pending in the same bucket.
	for _, id := range []q.StreamID{4, 8, 16, 20} {
		w.Bind(id)
	}
	for _, id := range []q.StreamID{0, 12, 24} {
		h := w.Pending(id)
		if h == nil {
			t.Fatalf("missing stream %d", id)
		}
		h.Apply(wire.Priority{Urgency: uint8(id / 4)}, true)
	}
	// Remove the middle entry before either neighbor.
	for _, id := range []q.StreamID{12, 24, 0} {
		want := wire.Priority{Urgency: uint8(id / 4)}
		if p := w.Bind(id); !p.Updated || p.Priority != want {
			t.Fatalf("stream %d got %v", id, p)
		}
	}
}

func TestPriorityWindowReordered(t *testing.T) {
	w := wire.NewRequestWindow(2)
	// Leave 0 pending while the other slot turns over repeatedly.
	w.Pending(0).Apply(wire.Priority{}, true)
	for id := q.StreamID(4); id <= 32; id += 4 {
		w.Bind(id + 1) // server bidirectional
		w.Bind(id + 2) // client unidirectional
		if w.Pending(id+4) != nil {
			t.Fatalf("stream %d is beyond the window", id+4)
		}
		if p := w.Bind(id); p.Targeted || p.Priority != wire.DefaultPriority() {
			t.Fatalf("stream %d inherited %v", id, p)
		}
		if w.Pending(id) != nil {
			t.Fatal("bound stream remains pending", id)
		}
	}
	if p := w.Bind(0); !p.Updated || p.Priority != (wire.Priority{}) {
		t.Fatal(p)
	}
}

func TestRequestWindowBound(t *testing.T) {
	w := wire.NewRequestWindow(2)
	// Introduce later streams while CONNECT 0 is still in flight.
	for id := q.StreamID(4); id <= 32; id += 4 {
		if w.Bound(id) || w.Bound(id+4) || w.Bound(0) {
			t.Fatal("unseen ID reported as bound", id)
		}
		w.Bind(id)
		if !w.Bound(id) || !w.Bound(4) || w.Bound(id+1) {
			t.Fatal("lost binding history", id)
		}
	}
	w.Bind(0)
	if !w.Bound(0) || w.Bound(36) {
		t.Fatal("delayed CONNECT")
	}
}

func BenchmarkPriorityWindow(b *testing.B) {
	for _, size := range []int{16, 4096} {
		for _, order := range []string{"ordered", "delayed"} {
			b.Run(strconv.Itoa(size)+"/"+order, func(b *testing.B) {
				w := wire.NewRequestWindow(size)
				p := wire.Priority{Urgency: 1, Incremental: true}
				var id q.StreamID
				if order == "delayed" {
					w.Pending(0).Apply(wire.Priority{Urgency: 7}, true)
					id = 4
				}
				b.ReportAllocs()
				for b.Loop() {
					w.Pending(id).Apply(p, true)
					if got := w.Bind(id); !got.Updated || got.Priority != p {
						b.Fatal(id, got)
					}
					id += 4
				}
				if order == "delayed" {
					if got := w.Bind(0); !got.Updated || got.Urgency != 7 {
						b.Fatal(got)
					}
				}
			})
		}
	}
}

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
	}
	// A standalone empty PRIORITY_UPDATE resets the entire dictionary.
	if p, ok := wire.ParsePriority(nil); !ok || p != wire.DefaultPriority() {
		t.Fatal(p, ok)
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

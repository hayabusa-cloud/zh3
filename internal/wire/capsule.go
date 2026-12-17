// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire

// Capsule consumes one fragment at a time, including across DATA frames.
// Payload storage belongs to the caller. Unknown capsules may be skipped.
type Capsule struct {
	Frame
	Payload bool
}

func (c *Capsule) Take(p []byte) (int, []byte, bool) {
	used := 0
	if !c.Payload {
		n, ok := c.Header(p, false)
		if !ok {
			return n, nil, false
		}
		c.Payload = true
		used = n
		p = p[n:]
	}
	part := p[:min(uint64(len(p)), c.Left)]
	done := c.Advance(len(part))
	c.Payload = !done
	return used + len(part), part, done
}

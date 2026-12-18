// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire

// Capsule consumes one fragment at a time, including across DATA frames.
// Payload storage belongs to the caller. Unknown capsules may be skipped.
type Capsule struct {
	Frame
	Size    uint64 // declared payload length once the header is complete
	Payload bool
}

func (c *Capsule) Take(p []byte) (int, []byte, bool) {
	used := 0
	if !c.Payload {
		n, ok := c.Header(p, false)
		if !ok {
			return n, nil, false
		}
		c.Size = c.Left
		used = n
		p = p[n:]
	}
	part := p[:min(uint64(len(p)), c.Left)]
	done := c.Advance(len(part))
	c.Payload = !done
	return used + len(part), part, done
}

// Collect places a fragment returned by Take in the caller's buffer.
// It returns a complete payload only on the final fragment. An oversized
// capsule is skipped in full, even when its last fragment would fit.
func (c *Capsule) Collect(dst, part []byte) []byte {
	if c.Size > uint64(len(dst)) {
		return nil
	}
	end := int(c.Size - c.Left)
	copy(dst[end-len(part):end], part)
	if c.Left != 0 {
		return nil
	}
	return dst[:end:end]
}

// Datagram borrows a complete message from the input when possible.
// The same size limit applies across all fragment boundaries.
func (c *Capsule) Datagram(dst, part []byte) []byte {
	if uint64(len(part)) == c.Size && len(part) <= len(dst) {
		return part[:len(part):len(part)]
	}
	return c.Collect(dst, part)
}

// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wt

import q "code.hybscloud.com/zqic"

const (
	Protocol      = "webtransport-h3"
	Uni           = 0x54
	Bidi          = 0x41
	Drain         = 0x78ae
	Close         = 0x2843
	Gone          = 0x170d7b68
	Rejected      = 0x3994bd84
	ProtocolError = 0x0817b3dd
)

func Prefix(dst []byte, session uint64, uni bool) []byte {
	kind := uint64(Bidi)
	if uni {
		kind = Uni
	}
	dst = q.AppendVarint(dst, kind)
	return q.AppendVarint(dst, session)
}

const first = 0x52e4a40fa8db

func Map(n uint32) uint64 { return first + uint64(n) + uint64(n)/30 }
func Unmap(code uint64) (uint32, bool) {
	if code < first || code > 0x52e5ac983162 || (code-33)%31 == 0 {
		return 0, false
	}
	n := code - first
	return uint32(n - n/31), true
}

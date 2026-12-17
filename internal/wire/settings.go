// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire

import q "code.hybscloud.com/zqic"

const (
	Connect      = 8
	Datagram     = 0x33
	WebTransport = 0x20b8933b
)

// Settings is committed only after validation of the complete frame.
type Settings struct {
	Connect, Datagram, WebTransport bool
	MaxFields                       uint64
}

func (s Settings) Append(dst []byte) []byte {
	dst = q.AppendVarint(dst, 6)
	dst = q.AppendVarint(dst, s.MaxFields)
	if s.Connect {
		dst = append(dst, Connect, 1)
	}
	if s.Datagram {
		dst = append(dst, Datagram, 1)
	}
	if s.WebTransport {
		dst = q.AppendVarint(dst, WebTransport)
		dst = append(dst, 1)
	}
	return dst
}

// SettingsStatus distinguishes an incomplete frame layout from a bad parameter.
type SettingsStatus uint8

const (
	SettingsOK SettingsStatus = iota
	SettingsTruncated
	SettingsInvalid
)

// ParseSettings reads a complete SETTINGS payload. No partial settings escape.
func ParseSettings(p []byte) (Settings, SettingsStatus) {
	var seen uint64
	var seenWT bool
	s := Settings{MaxFields: q.MaxVarint}
	for len(p) > 0 {
		id, k := q.ConsumeVarint(p)
		v, n := q.ConsumeVarint(p[k:])
		if k == 0 || n == 0 {
			return Settings{}, SettingsTruncated
		}
		p = p[k+n:]

		// All supported IDs except WebTransport fit in a one-byte varint.
		// Unknown extensions never consume slots (RFC 9114 section 7.2.4).
		if id < 64 {
			bit := uint64(1) << id
			if seen&bit != 0 {
				return Settings{}, SettingsInvalid
			}
			seen |= bit
		}
		switch id {
		case 2, 3, 4, 5:
			return Settings{}, SettingsInvalid
		case 6:
			s.MaxFields = v
		case Connect, Datagram, WebTransport:
			if v > 1 {
				return Settings{}, SettingsInvalid
			}
			switch id {
			case Connect:
				s.Connect = v == 1
			case Datagram:
				s.Datagram = v == 1
			case WebTransport:
				if seenWT {
					return Settings{}, SettingsInvalid
				}
				seenWT = true
				s.WebTransport = v == 1
			}
		}
	}
	return s, SettingsOK
}

func SplitDatagram(p []byte) (q.StreamID, []byte, bool) {
	id, n := q.ConsumeVarint(p)
	if n == 0 || id >= 1<<60 {
		return 0, nil, false
	}
	return q.StreamID(id * 4), p[n:], true
}

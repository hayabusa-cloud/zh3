// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire

import "bytes"

// A Structured Fields string has a unique spelling for each value.
// Compare the escaped contents directly and discard validated parameters.
func (f *structuredField) protocol() (string, bool) {
	f.skipOWS()
	if !f.take('"') {
		return "", false
	}
	start := f.pos
	if !f.quoted(false) {
		return "", false
	}
	value := f.data[start : f.pos-1]
	if !f.params() {
		return "", false
	}
	f.skipOWS()
	return value, true
}

// Protocol reads the single string selected in a WT-Protocol field.
func Protocol(data string) (string, bool) {
	f := structuredField{data: data}
	value, ok := f.protocol()
	return value, ok && f.pos == len(data)
}

// Protocols holds the optional choices for one pending CONNECT. A zero
// separator cannot occur in a string and costs less than its two quotes.
type Protocols []byte

// Offer validates one list field. A required token needs only a membership
// check. Otherwise the caller supplies storage for the field section.
// An invalid field or insufficient space discards the entire list.
func (p *Protocols) Offer(data, required string) (match, valid bool) {
	f := structuredField{data: data}
	buf, n := (*p)[:cap(*p)], len(*p)
	for {
		value, ok := f.protocol()
		if !ok {
			break
		}
		if required == "" {
			if len(value) >= len(buf)-n {
				break
			}
			n += copy(buf[n:], value)
			buf[n] = 0
			n++
		} else if value == required {
			match = true
		}
		if f.pos == len(data) {
			*p = buf[:n]
			return match, true
		}
		if !f.take(',') {
			break
		}
	}
	*p = (*p)[:0]
	return false, false
}

// Contains compares complete choices, including an empty string.
func (p Protocols) Contains(value string) bool {
	for len(p) != 0 {
		i := bytes.IndexByte(p, 0)
		if string(p[:i]) == value {
			return true
		}
		p = p[i+1:]
	}
	return false
}

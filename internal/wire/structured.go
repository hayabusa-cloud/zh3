// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package wire

import (
	"strings"
	"unicode/utf8"
)

// Shared RFC 9651 cursor for HTTP priorities and WebTransport protocols.
type structuredField struct {
	data string
	pos  int
}

func (f *structuredField) take(c byte) bool {
	if f.pos == len(f.data) || f.data[f.pos] != c {
		return false
	}
	f.pos++
	return true
}

func (f *structuredField) skipOWS() {
	for f.take(' ') || f.take('\t') {
	}
}

func lower(c byte) bool { return c >= 'a' && c <= 'z' }
func alpha(c byte) bool { return lower(c) || c >= 'A' && c <= 'Z' }
func digit(c byte) bool { return c >= '0' && c <= '9' }

func (f *structuredField) key() string {
	start := f.pos
	if start == len(f.data) || !lower(f.data[start]) && f.data[start] != '*' {
		return ""
	}
	f.pos++
	for f.pos < len(f.data) {
		b := f.data[f.pos]
		if !lower(b) && !digit(b) && strings.IndexByte("_-.*", b) < 0 {
			break
		}
		f.pos++
	}
	return f.data[start:f.pos]
}

func (f *structuredField) params() bool {
	for f.take(';') {
		for f.take(' ') {
		}
		if len(f.key()) == 0 || f.take('=') && !f.bare() {
			return false
		}
	}
	return true
}

func (f *structuredField) member() bool {
	if !f.take('(') {
		return f.bare()
	}
	for {
		for f.take(' ') {
		}
		if f.take(')') {
			return true
		}
		if !f.bare() || !f.params() || f.pos == len(f.data) || f.data[f.pos] != ' ' && f.data[f.pos] != ')' {
			return false
		}
	}
}

func (f *structuredField) digits() int {
	start := f.pos
	for f.pos < len(f.data) && digit(f.data[f.pos]) {
		f.pos++
	}
	return f.pos - start
}

func (f *structuredField) bare() bool {
	if f.pos == len(f.data) {
		return false
	}
	first := f.data[f.pos]
	switch {
	case first == '-' || digit(first) || first == '@':
		date := f.take('@')
		f.take('-')
		n := f.digits()
		if !date && f.take('.') {
			fraction := f.digits()
			return n >= 1 && n <= 12 && fraction >= 1 && fraction <= 3
		}
		return n >= 1 && n <= 15
	case first == '?':
		f.pos++
		return f.take('0') || f.take('1')
	case first == '"' || first == '%':
		display := f.take('%')
		return f.take('"') && f.quoted(display)
	case first == ':':
		f.pos++
		end := strings.IndexByte(f.data[f.pos:], ':')
		if end < 0 {
			return false
		}
		encoded := f.data[f.pos : f.pos+end]
		f.pos += end + 1
		body := strings.TrimRight(encoded, "=")
		padding := len(encoded) - len(body)
		for i := range len(body) {
			b := body[i]
			if !alpha(b) && !digit(b) && b != '+' && b != '/' {
				return false
			}
		}
		return len(body)%4 != 1 && (padding == 0 || padding <= 2 && len(encoded)%4 == 0)
	case alpha(first) || first == '*':
		f.pos++
		for f.pos < len(f.data) {
			b := f.data[f.pos]
			if !alpha(b) && !digit(b) && strings.IndexByte("!#$%&'*+-.^_\x60|~:/", b) < 0 {
				break
			}
			f.pos++
		}
		return true
	}
	return false
}

// A display string uses percent-encoded UTF-8. Its quotes and backslashes
// have different escaping rules from an ordinary Structured Fields string.
func (f *structuredField) quoted(display bool) bool {
	var runeBytes [utf8.UTFMax]byte
	n := 0
	for f.pos < len(f.data) {
		b := f.data[f.pos]
		f.pos++
		switch {
		case b == '"':
			return n == 0
		case b < 0x20 || b > 0x7e:
			return false
		case !display && b == '\\':
			if !f.take('"') && !f.take('\\') {
				return false
			}
		case display:
			if b == '%' {
				if len(f.data)-f.pos < 2 {
					return false
				}
				hi := strings.IndexByte("0123456789abcdef", f.data[f.pos])
				lo := strings.IndexByte("0123456789abcdef", f.data[f.pos+1])
				if hi < 0 || lo < 0 {
					return false
				}
				b = byte(hi<<4 | lo)
				f.pos += 2
			}
			runeBytes[n] = b
			n++
			if utf8.FullRune(runeBytes[:n]) {
				if !utf8.Valid(runeBytes[:n]) {
					return false
				}
				n = 0
			}
		}
	}
	return false
}

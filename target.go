// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package zh3

import "strings"

// Validate the original fields before opening a stream or invoking policy.
// RFC 9114 section 4.3.1 (erratum 7014) permits repeated leading slashes.
func (h *section) validTarget(host string) bool {
	if host != "" && h.authority != "" && (len(host) != len(h.authority) || !strings.EqualFold(host, h.authority)) {
		return false
	}
	if h.method == "CONNECT" && h.protocol == "" {
		return h.scheme == "" && h.path == "" && validAuthority(h.authority, true)
	}
	if h.protocol != "" && (h.method != "CONNECT" || h.authority == "" || !token(h.protocol, false)) {
		return false
	}
	if h.authority == "" && host == "" {
		// RFC 8089 section 2 permits file:/path without an authority.
		// A local path starts with one slash and has no query.
		rest, ok := strings.CutPrefix(h.path, "/")
		return ok && strings.EqualFold(h.scheme, "file") && !strings.HasPrefix(rest, "/") && uriPart(rest, ":@/")
	}
	if !validScheme(h.scheme) || !validPath(h.method, h.path) {
		return false
	}
	if h.authority == "" {
		return validAuthority(host, false)
	}
	authority := h.authority
	if user, rest, found := strings.Cut(authority, "@"); found {
		if host != "" || strings.EqualFold(h.scheme, "http") || strings.EqualFold(h.scheme, "https") || !uriPart(user, ":") {
			return false
		}
		authority = rest
	}
	return validAuthority(authority, false)
}

func validPath(method, path string) bool {
	if path == "*" {
		return method == "OPTIONS"
	}
	return strings.HasPrefix(path, "/") && uriPart(path[1:], ":@/?")
}

func alpha(b byte) bool { return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' }

func hexDigit(b byte) bool {
	return '0' <= b && b <= '9' || 'a' <= b && b <= 'f' || 'A' <= b && b <= 'F'
}

func validScheme(s string) bool {
	if s == "" || !alpha(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		b := s[i]
		if !alpha(b) && (b < '0' || b > '9') && b != '+' && b != '-' && b != '.' {
			return false
		}
	}
	return true
}

// RFC 3986 unreserved, sub-delims and percent escapes, plus the delimiters
// of this component. A query adds '?' to the path alphabet, so one pass
// validates both without splitting or decoding the target.
func uriPart(s, extra string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if alpha(b) || '0' <= b && b <= '9' || strings.IndexByte("-._~!$&'()*+,;=", b) >= 0 || strings.IndexByte(extra, b) >= 0 {
			continue
		}
		if b != '%' || i+2 >= len(s) || !hexDigit(s[i+1]) || !hexDigit(s[i+2]) {
			return false
		}
		i += 2
	}
	return true
}

func validAuthority(s string, connect bool) bool {
	var port string
	if strings.HasPrefix(s, "[") {
		literal, suffix, ok := strings.Cut(s[1:], "]")
		if !ok || !ipLiteral(literal) {
			return false
		}
		if suffix != "" {
			port, ok = strings.CutPrefix(suffix, ":")
			if !ok {
				return false
			}
		}
	} else {
		host, p, _ := strings.Cut(s, ":")
		if host == "" || !uriPart(host, "") {
			return false
		}
		port = p
	}
	// Ordinary CONNECT has no default port (RFC 9110 section 9.3.6).
	if connect {
		n, ok := decimal(port)
		return ok && n > 0 && n <= 65535
	}
	for i := range len(port) {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	return true
}

func ipLiteral(s string) bool {
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		// IPvFuture has a hexadecimal version and an opaque address.
		version, addr, _ := strings.Cut(s[1:], ".")
		return hexDigits(version) && addr != "" && !strings.Contains(addr, "%") && uriPart(addr, ":")
	}

	// RFC 3986 §3.2.2. Count 16-bit words without constructing an
	// address or allocating a parse error. A single :: elides at least one.
	s, compressed := strings.CutPrefix(s, "::")
	words := 0
	for s != "" {
		group, rest, more := strings.Cut(s, ":")
		if !more && strings.Contains(group, ".") {
			if !ipv4Tail(group) {
				return false
			}
			words += 2
			break
		}
		if len(group) > 4 || !hexDigits(group) {
			return false
		}
		words++
		if !more {
			break
		}
		if rest == "" || words == 8 {
			return false
		}
		if rest[0] == ':' {
			if compressed {
				return false
			}
			compressed = true
			rest = rest[1:]
		}
		s = rest
	}
	return compressed && words < 8 || !compressed && words == 8
}

func hexDigits(s string) bool {
	for i := range len(s) {
		if !hexDigit(s[i]) {
			return false
		}
	}
	return s != ""
}

func ipv4Tail(s string) bool {
	for i := range 4 {
		part, rest, more := strings.Cut(s, ".")
		if more != (i < 3) || len(part) > 3 || len(part) > 1 && part[0] == '0' {
			return false
		}
		if n, ok := decimal(part); !ok || n > 255 {
			return false
		}
		s = rest
	}
	return true
}

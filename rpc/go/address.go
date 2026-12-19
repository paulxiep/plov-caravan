package caravanrpc

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	reDottedOctet = regexp.MustCompile(`^(?:0|[1-9][0-9]{0,2})$`)
	reHextet      = regexp.MustCompile(`^[0-9A-Fa-f]{1,4}$`)
	rePort        = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)
	reBaseAddress = regexp.MustCompile(`^(https?)://(\[[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*\]|[A-Za-z0-9.-]+)(?::([0-9]{1,5}))?/?$`)
	reBindAddress = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*\]|[A-Za-z0-9.-]+):([1-9][0-9]{0,4})$`)
)

type baseAddress struct {
	scheme string
	host   string
	port   *int
}

// parsePort parses a decimal port 1..65535 with no sign, space, or leading zero.
func parsePort(text string) (int, bool) {
	if !rePort.MatchString(text) {
		return 0, false
	}
	port, err := strconv.Atoi(text)
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

func isDottedQuad(text string) bool {
	octets := strings.Split(text, ".")
	if len(octets) != 4 {
		return false
	}
	for _, octet := range octets {
		if !reDottedOctet.MatchString(octet) {
			return false
		}
		v, err := strconv.Atoi(octet)
		if err != nil || v > 255 {
			return false
		}
	}
	return true
}

// isIPv6 validates RFC 4291 section 2.2 text form: eight 16-bit groups,
// at most one "::" compressing one or more zero groups, and an optional
// trailing IPv4 dotted quad.
func isIPv6(text string) bool {
	halves := strings.Split(text, "::")
	if len(halves) > 2 {
		return false
	}
	var groups []string
	for _, half := range halves {
		if half != "" {
			groups = append(groups, strings.Split(half, ":")...)
		}
	}
	embedded := false
	var last string
	if len(groups) > 0 {
		last = groups[len(groups)-1]
		embedded = strings.Contains(last, ".")
	}
	if embedded && (!strings.HasSuffix(text, last) || strings.HasSuffix(text, "::")) {
		return false
	}
	hextets := groups
	if embedded {
		hextets = groups[:len(groups)-1]
	}
	for _, group := range hextets {
		if !reHextet.MatchString(group) {
			return false
		}
	}
	if embedded && !isDottedQuad(last) {
		return false
	}
	count := len(hextets)
	if embedded {
		count += 2
	}
	if len(halves) == 2 {
		return count <= 7
	}
	return count == 8
}

func isAllASCII(s string, pred func(byte) bool) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !pred(s[i]) {
			return false
		}
	}
	return true
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }
func isOctalDigit(b byte) bool { return b >= '0' && b <= '7' }
func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

// ipv4Number parses a WHATWG URL IPv4 number: decimal, 0x hex, or leading-zero
// octal; an empty rest after the prefix is 0. overflow is true when the digits
// match the radix grammar but exceed uint64.
func ipv4Number(part string) (val uint64, overflow bool, ok bool) {
	if part == "" {
		return 0, false, false
	}
	base := 10
	digits := part
	if len(part) >= 2 && part[0] == '0' && (part[1] == 'x' || part[1] == 'X') {
		base = 16
		digits = part[2:]
	} else if len(part) >= 2 && part[0] == '0' {
		base = 8
		digits = part[1:]
	}
	if digits == "" {
		return 0, false, true
	}
	switch base {
	case 16:
		if !isAllASCII(digits, isHexDigit) {
			return 0, false, false
		}
	case 8:
		if !isAllASCII(digits, isOctalDigit) {
			return 0, false, false
		}
	default:
		if !isAllASCII(digits, isASCIIDigit) {
			return 0, false, false
		}
	}
	v, err := strconv.ParseUint(digits, base, 64)
	if err != nil {
		return 0, true, true
	}
	return v, false, true
}

func withoutTrailingDot(labels []string) []string {
	if len(labels) > 1 && labels[len(labels)-1] == "" {
		return labels[:len(labels)-1]
	}
	return labels
}

func endsInNumber(labels []string) bool {
	parts := withoutTrailingDot(labels)
	if len(parts) == 0 {
		return false
	}
	last := parts[len(parts)-1]
	if last == "" {
		return false
	}
	if isAllASCII(last, isASCIIDigit) {
		return true
	}
	_, _, ok := ipv4Number(last)
	return ok
}

func ipv4Parses(labels []string) bool {
	parts := withoutTrailingDot(labels)
	if len(parts) == 0 || len(parts) > 4 {
		return false
	}
	nums := make([]uint64, len(parts))
	for i, part := range parts {
		v, overflow, ok := ipv4Number(part)
		if !ok || overflow {
			return false
		}
		nums[i] = v
	}
	for i := 0; i < len(nums)-1; i++ {
		if nums[i] > 255 {
			return false
		}
	}
	limit := uint64(1) << (8 * uint(5-len(parts)))
	return nums[len(nums)-1] < limit
}

func isDomain(host string) bool {
	labels := strings.Split(host, ".")
	return !endsInNumber(labels) || ipv4Parses(labels)
}

func isHost(host string) bool {
	if strings.HasPrefix(host, "[") {
		return strings.HasSuffix(host, "]") && isIPv6(host[1:len(host)-1])
	}
	return isDomain(host)
}

func parseBaseAddress(text string) (*baseAddress, bool) {
	m := reBaseAddress.FindStringSubmatch(text)
	if m == nil {
		return nil, false
	}
	scheme := m[1]
	host := m[2]
	if (scheme != "http" && scheme != "https") || !isHost(host) {
		return nil, false
	}
	var portPtr *int
	if m[3] != "" {
		p, err := strconv.Atoi(m[3])
		if err != nil || p < 1 || p > 65535 {
			return nil, false
		}
		portPtr = &p
	}
	return &baseAddress{
		scheme: scheme,
		host:   host,
		port:   portPtr,
	}, true
}

func parseBindAddress(text string) (host string, port int, ok bool) {
	m := reBindAddress.FindStringSubmatch(text)
	if m == nil {
		return "", 0, false
	}
	host = m[1]
	port, ok = parsePort(m[2])
	if !ok {
		return "", 0, false
	}
	if strings.HasPrefix(host, "[") && (!strings.HasSuffix(host, "]") || !isIPv6(host[1:len(host)-1])) {
		return "", 0, false
	}
	return host, port, true
}

func bracketHost(host string) string {
	if isIPv6(host) {
		return "[" + host + "]"
	}
	return host
}

func unbracketHost(host string) string {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		return host[1 : len(host)-1]
	}
	return host
}

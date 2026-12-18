// Package startup provides shared helpers for the Caravan RPC Start-up
// Contract (wire/startup-v2.md) using only the Go standard library.
package startup

// SettingSuffix converts an interface name matching ^[A-Z][A-Za-z0-9]*$ into
// its acronym-aware ASCII upper-snake-case setting suffix per
// wire/startup-v2.md §2.
//
// An underscore is inserted before an ASCII uppercase letter at index i > 0
// when:
//   - the preceding byte is an ASCII lowercase letter or digit, or
//   - the preceding byte is an ASCII uppercase letter and the following byte
//     is an ASCII lowercase letter.
//
// All ASCII letters are then uppercased.
func SettingSuffix(iface string) string {
	if iface == "" {
		return ""
	}
	out := make([]byte, 0, len(iface)+4)
	for i := 0; i < len(iface); i++ {
		c := iface[i]
		if i > 0 && isUpper(c) {
			prev := iface[i-1]
			if isLower(prev) || isDigit(prev) {
				out = append(out, '_')
			} else if isUpper(prev) && i+1 < len(iface) && isLower(iface[i+1]) {
				out = append(out, '_')
			}
		}
		if isLower(c) {
			c -= 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out)
}

func isUpper(b byte) bool { return b >= 'A' && b <= 'Z' }
func isLower(b byte) bool { return b >= 'a' && b <= 'z' }
func isDigit(b byte) bool { return b >= '0' && b <= '9' }

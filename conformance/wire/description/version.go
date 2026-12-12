package description

import (
	"errors"
	"strconv"
)

// MaxVersionComponent is the largest value of one version component,
// 2^53−1, the largest integer every SDK's JSON number reads exactly.
const MaxVersionComponent = 1<<53 - 1

// Version is an interface version, M.n.p. It is comparable with ==.
type Version struct {
	Major, Minor, Patch uint64
}

// ParseVersion reads s as M.n.p: three components of ASCII digits separated
// by '.', with nothing before or after; zero is permitted, a component of
// more than one digit does not start with '0', and each component is at most
// MaxVersionComponent. The same grammar applies to a description's "version"
// and to the version in an X-Caravan-Rpc-Interface header.
func ParseVersion(s string) (Version, error) {
	var c [3]uint64
	rest := s
	for i := range c {
		part := rest
		if i < 2 {
			j := indexByte(rest, '.')
			if j < 0 {
				return Version{}, errors.New("version must be three components M.n.p")
			}
			part, rest = rest[:j], rest[j+1:]
		}
		n, err := parseComponent(part)
		if err != nil {
			return Version{}, err
		}
		c[i] = n
	}
	return Version{Major: c[0], Minor: c[1], Patch: c[2]}, nil
}

func indexByte(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}

func parseComponent(part string) (uint64, error) {
	if part == "" {
		return 0, errors.New("a version component is empty")
	}
	if len(part) > 1 && part[0] == '0' {
		return 0, errors.New("a version component of more than one digit starts with 0")
	}
	var n uint64
	for i := 0; i < len(part); i++ {
		b := part[i]
		if b < '0' || b > '9' {
			return 0, errors.New("a version component holds a character other than an ASCII digit")
		}
		if n > (MaxVersionComponent-uint64(b-'0'))/10 {
			return 0, errors.New("a version component is above 9007199254740991")
		}
		n = n*10 + uint64(b-'0')
	}
	return n, nil
}

// String writes v as M.n.p.
func (v Version) String() string {
	return strconv.FormatUint(v.Major, 10) + "." + strconv.FormatUint(v.Minor, 10) + "." + strconv.FormatUint(v.Patch, 10)
}

// Serves reports whether a provider at version v serves a caller built at
// version caller of the same interface: the majors are equal and the caller's
// minor is not above the provider's. The patch is ignored.
func (v Version) Serves(caller Version) bool {
	return caller.Major == v.Major && caller.Minor <= v.Minor
}

package composefile

import (
	"fmt"
	"testing"
)

// TestShortRanges: a range of the host goes up, and fits the container's, wherever the
// bytes settle that. A variable in the address settles nothing about either. What is
// refused and read is what Docker Compose refuses and reads.
func TestShortRanges(t *testing.T) {
	t.Parallel()
	const (
		down    = "the range of ports of the host here goes down"
		unequal = "the range of the host and that of the container are not equally wide"
	)
	for _, tc := range []struct {
		mapping  string
		refused  string // the message, and empty for a mapping that is read
		from, to int    // the container ports that are kept, and 0 when not settled
	}{
		{"8080:80-81", unequal, 0, 0},
		{"8080-8081:80-82", unequal, 0, 0},
		{"8082-8080:80", down, 0, 0},
		{"80-80:80-81", unequal, 0, 0},
		{"8080-8082:80-81", unequal, 0, 0},
		{"0:80-81", unequal, 0, 0},
		{"127.0.0.1:8080:80-81", unequal, 0, 0},
		{"[::1]:8082-8080:80", down, 0, 0},
		{"::1:8080:80-81/udp", unequal, 0, 0},
		{"8082-8080:80-82", down, 0, 0},
		{"127.0.0.1:8082-8080:80", down, 0, 0},
		{"8080-8080:80-81", unequal, 0, 0},
		{"${IP}:8080:80-81", unequal, 0, 0},
		{"${IP:-127.0.0.1}:8080:80-81", unequal, 0, 0},
		{"${IP}:8082-8080:80", down, 0, 0},
		{"${IP:-127.0.0.1}:8082-8080:80", down, 0, 0},
		{"8082-8080:${P:-80}", down, 0, 0},
		{"8082-8080:${P}", down, 0, 0},
		{"${IP}:8082-8080:${P}", down, 0, 0},

		{"8080-8082:80", "", 80, 80},
		{"8080-8081:80-81", "", 80, 81},
		{"127.0.0.1:8080-8081:80-81/udp", "", 80, 81},
		{"80-81", "", 80, 81},
		{"0:80", "", 80, 80},
		{"8081:80-80", "", 80, 80},
		{"127.0.0.1::8080", "", 8080, 8080},
		{"127.0.0.1::80-81", "", 80, 81},
		{":80-81", "", 80, 81},
		{"0.0.0.0::80", "", 80, 80},
		{"[::1]:80:80", "", 80, 80},
		{"[::1]::80-81", "", 80, 81},
		{"::1:80:80", "", 80, 80},
		{"127.0.0.1:0:80", "", 80, 80},
		{"80/udp", "", 80, 80},

		{"0-0:80", "", 80, 80},

		// A variable in the port of the host or in the container's part leaves the widths
		// open.
		{"${HP}:80-81", "", 80, 81},
		{"127.0.0.1:${HP}:80-81", "", 80, 81},
		{"${X}8080:80-81", "", 80, 81},
		{"80${N}:80-81", "", 80, 81},
		{"8082-${P}:80", "", 80, 80},
		{"${IP}:8080-8081:80-81", "", 80, 81},
		{"8080:${P}-81", "", 0, 0},
		{"${IP}:8080:${P:-80}", "", 0, 0},
	} {
		// The same text in two places comes to the same.
		text := fmt.Sprintf("services: { a: { ports: [%q] }, b: { ports: [%q] } }", tc.mapping, tc.mapping)
		f, found, _ := Read("", []byte(text))
		if tc.refused != "" {
			if f != nil || len(found) != 2 {
				t.Errorf("%s: read %t, findings %v", tc.mapping, f != nil, found)
				continue
			}
			for i, name := range []string{"a", "b"} {
				if d := found[i]; d.Code != "compose.syntax" || d.Message != tc.refused || d.Pointer != "/services/"+name+"/ports/0" {
					t.Errorf("%s: %+v", tc.mapping, d)
				}
			}
			continue
		}
		if f == nil {
			t.Errorf("%s: %v", tc.mapping, found)
			continue
		}
		for _, name := range []string{"a", "b"} {
			s, _ := f.Service(name)
			if p := s.Ports(); len(p) != 1 || p[0].From != tc.from || p[0].To != tc.to || p[0].Settled != (tc.from > 0) {
				t.Errorf("%s: %+v", tc.mapping, p)
			}
		}
	}
}

// TestShortForms: further mappings, each with the problem it has or with what is kept of
// it, as Docker Compose refuses or reads them.
func TestShortForms(t *testing.T) {
	t.Parallel()
	const read = problem(-1)
	for _, tc := range []struct {
		mapping  string
		wrong    problem
		from, to int    // 0 when not settled
		protocol string // empty when not settled
	}{
		{"fe80::1%eth0:80:80", badHost, 0, 0, ""},
		{"[fe80::1%eth0]:80:80", badHost, 0, 0, ""},
		{"[]:80:80", read, 80, 80, "tcp"},
		{"::::80", read, 80, 80, "tcp"},

		{"8080:80-81/${PROTO}", unequalRanges, 0, 0, ""},
		{"8080:80-81/${PROTO:-tcp}", unequalRanges, 0, 0, ""},
		{"8080-8081:80-82/$PROTO", unequalRanges, 0, 0, ""},
		{"8082-8080:80/${PROTO}", hostRangeDown, 0, 0, ""},
		{"8080-8081:80-81/${PROTO}", read, 0, 0, ""},
		{"8080:80/${PROTO:-a/b}", read, 0, 0, ""},
		{"80-81/${PROTO}", read, 0, 0, ""},
		{"8080:${P:-80-81/tcp}", read, 0, 0, ""},

		{"${}:80", badHost, 0, 0, ""},
		{"${}", badPort, 0, 0, ""},
		{"8080:${:-80}", badPort, 0, 0, ""},
		{"8080:80/${}", badPort, 0, 0, ""},

		// Where only the protocol holds a variable, the ports are judged as they are
		// beside a plain protocol.
		{"90-80/${P}", badPort, 0, 0, ""},
		{"8080-8090:90-80/${P}", badPort, 0, 0, ""},
		{"90-80/${P:-udp}", badPort, 0, 0, ""},
		{"99999/${P}", badPort, 0, 0, ""},
		{"8080:99999/${P}", badPort, 0, 0, ""},
		{"abc/${P}", badPort, 0, 0, ""},
		{"8080:80-81-82/${P}", badPort, 0, 0, ""},
		{"0/${P}", badPort, 0, 0, ""},
		{"8080:/${P}", badPort, 0, 0, ""},
		{"/${P}", badPort, 0, 0, ""},
		// Docker Compose reads this one as 80. The rule on a leading zero is the reader's
		// own, and is the same whatever the protocol: see TestLeadingZero.
		{"080/${P}", badPort, 0, 0, ""},
		{"80:80/tcp${P}", read, 0, 0, ""},
		{"0-1:80-81/${P}", read, 0, 0, ""},
		{"80/${P:-udp}", read, 0, 0, ""},
		// Docker Compose refuses this one for its ranges. A variable in the port piece
		// leaves them open here.
		{"8080:80-81${P}/tcp", read, 0, 0, ""},

		{"80/tcp/x", badPort, 0, 0, ""},
		{"80-81-82", badPort, 0, 0, ""},
		{"8080-8081-8082:80", badHost, 0, 0, ""},
		{"80:0", badPort, 0, 0, ""},
		{"0", badPort, 0, 0, ""},
		{"65536", badPort, 0, 0, ""},
		{"8080:65536", badPort, 0, 0, ""},
		{"80/TCP", read, 80, 80, "tcp"},
		{"1-65535:1-65535", read, 1, 65535, "tcp"},
	} {
		f, found, _ := Read("", fmt.Appendf(nil, "services: { a: { ports: [%q] } }", tc.mapping))
		if tc.wrong != read {
			if f != nil || len(found) != 1 || found[0].Message != words[tc.wrong].message {
				t.Errorf("%s: read %t, findings %v", tc.mapping, f != nil, found)
			}
			continue
		}
		if f == nil {
			t.Errorf("%s: %v", tc.mapping, found)
			continue
		}
		s, _ := f.Service("a")
		if p := s.Ports(); len(p) != 1 || p[0].From != tc.from || p[0].To != tc.to || p[0].Protocol != tc.protocol || p[0].Settled != (tc.from > 0) {
			t.Errorf("%s: %+v", tc.mapping, p)
		}
	}
}

// TestNoName: braces that begin with no name are no variable, in any field that must come
// to a number or a word.
func TestNoName(t *testing.T) {
	t.Parallel()
	for text, wrong := range map[string]problem{
		"expose: ['${}']":                          badPort,
		"ports: [{ target: '${}' }]":               badPort,
		"ports: [{ target: 80, protocol: '${}' }]": badPort,
		"scale: '${}'":                             badCount,
		"deploy: { replicas: '${}' }":              badCount,
		"deploy: { mode: '${}' }":                  badMode,
		"env_file: [{ path: a, required: '${}' }]": badRequired,
	} {
		f, found, _ := Read("", []byte("services: { a: { "+text+" } }"))
		if f != nil || len(found) != 1 || found[0].Message != words[wrong].message {
			t.Errorf("%s: read %t, findings %v", text, f != nil, found)
		}
	}
}

// TestLeadingZero: Docker Compose reads the container port "080" as 80, and it is refused
// here. The port of the host is not kept, so a zero before it changes nothing.
func TestLeadingZero(t *testing.T) {
	t.Parallel()
	for mapping, read := range map[string]bool{"080": false, "8080:080": false, "080:80": true} {
		f, found, _ := Read("", fmt.Appendf(nil, "services: { a: { ports: [%q] } }", mapping))
		if (f != nil) != read || !read && (len(found) != 1 || found[0].Message != words[badPort].message) {
			t.Errorf("%s: read %t, findings %v", mapping, f != nil, found)
		}
	}
}

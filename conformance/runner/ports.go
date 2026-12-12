package main

// Ports the runner gives the children it starts.
//
// The start-up contract gives a child a port number in its settings (PORT,
// CARAVAN_RPC_BIND_ADDR, a cli entry's --port), and the child must bind
// exactly that port; the runner checks that it did. So the runner cannot hold
// the port while the child binds it. A port taken from the system with port 0
// and given back can be handed by the system to any other process before the
// child binds it: to a listener asking for port 0, or as the local port of an
// outgoing connection.
//
// So the runner chooses only ports the system never hands out by itself:
// unprivileged ports outside the system's automatic (ephemeral) range, from
// portBandLow up first, then below it. Other runners choose from the same
// ports, so each reservation is made in the port space itself, which every
// process on the host shares: an even port p is reserved by listening on
// the loopback address at p+1, its token, which the reserving runner holds
// until the child given p has been stopped. A second runner cannot listen on
// the token while the first holds it, and the system closes the token when
// its runner exits. After the token is held, p is checked free; a port
// another program has bound is passed over.
//
// That leaves a program that binds that exact port number in between. Then
// the child cannot bind its port, and fails like any other child that cannot.
// Nothing is retried. The runner talks to the port only after the child has
// announced that it holds it (listening.go), so answers from another process
// never count for the child.
//
// The default port 8080, which a case with no port setting binds, is
// reserved the same way, through 8081, by every case that touches it, and no
// such case runs without the reservation. A case that finds it reserved waits,
// until its deadline, for the holder to give it up (reserveDefaultPort). Each
// token greets whoever connects to it, so that a waiting runner can tell
// another runner from a program that will never give the token up.
//
// The automatic range is read from the system on Linux. Elsewhere it is taken
// to be 49152-65535, those systems' default.

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// The ports searched first, then those from portUnprivileged up to them.
	portBandLow      = 20000
	portBandHigh     = 65535
	portUnprivileged = 1024
	// portDefault is the port a server binds when no setting names one; the
	// runner holds it while a case expects no socket, and gives it to no child.
	portDefault = 8080
	// portTries bounds the ports looked at for one reservation.
	portTries = 4096
)

// afterPortsReserved is called with the ports of each reservation, before
// they are given to a child. Tests set it to act in that window.
var afterPortsReserved = func([]int) {}

// portStart picks where the search through n candidate pairs begins. Tests
// set it, to make processes contend for the same ports.
var portStart = func(n int) int { return rand.IntN(n) }

// portSpan is the ports lo to hi, both included.
type portSpan struct{ lo, hi int }

// pairs is the number of even ports p in s with p+1 also in s.
func (s portSpan) pairs() int {
	even := s.lo + s.lo%2
	if even+1 > s.hi {
		return 0
	}
	return (s.hi - even + 1) / 2
}

// outside returns the parts of lo..hi that lie outside autoLo..autoHi.
func outside(lo, hi, autoLo, autoHi int) []portSpan {
	var spans []portSpan
	if autoLo > lo {
		spans = append(spans, portSpan{lo, min(autoLo-1, hi)})
	}
	if autoHi < hi {
		spans = append(spans, portSpan{max(autoHi+1, lo), hi})
	}
	return spans
}

// candidatePorts returns, in search order, the unprivileged ports outside the
// automatic range autoLo to autoHi: those from portBandLow up, then those
// below. preferred is the number of pairs in the first group.
func candidatePorts(autoLo, autoHi int) (spans []portSpan, preferred int) {
	spans = outside(portBandLow, portBandHigh, autoLo, autoHi)
	for _, s := range spans {
		preferred += s.pairs()
	}
	spans = append(spans, outside(portUnprivileged, portBandLow-1, autoLo, autoHi)...)
	return spans, preferred
}

// automaticPortRange returns the range from which the system picks ports by
// itself: for a bind to port 0, and for the local end of an outgoing
// connection.
func automaticPortRange() (lo, hi int) {
	if runtime.GOOS != "linux" && runtime.GOOS != "android" {
		return 49152, 65535
	}
	if raw, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range"); err == nil {
		if f := strings.Fields(string(raw)); len(f) == 2 {
			lo, err1 := strconv.Atoi(f[0])
			hi, err2 := strconv.Atoi(f[1])
			if err1 == nil && err2 == nil && 0 < lo && lo <= hi && hi <= 65535 {
				return lo, hi
			}
		}
	}
	// Unreadable: the default's start, and everything above it.
	return 32768, 65535
}

// portBook is this process's record of the ports it has reserved, each with
// the token it holds for it.
var portBook struct {
	once           sync.Once
	err            error
	autoLo, autoHi int
	spans          []portSpan
	total          int // candidate pairs in all spans

	mu   sync.Mutex
	held map[int]*portToken
	next int
}

func portBookReady() error {
	b := &portBook
	b.once.Do(func() {
		b.autoLo, b.autoHi = automaticPortRange()
		var preferred int
		b.spans, preferred = candidatePorts(b.autoLo, b.autoHi)
		for _, s := range b.spans {
			b.total += s.pairs()
		}
		if b.total == 0 {
			b.err = fmt.Errorf("no unprivileged port lies outside the system's automatic port range %d-%d", b.autoLo, b.autoHi)
			return
		}
		b.held = map[int]*portToken{}
		if preferred > 0 {
			b.next = portStart(preferred)
		} else {
			b.next = portStart(b.total)
		}
	})
	return b.err
}

// reservePorts reserves n distinct ports for one child. Call release once
// the child has been stopped; it may be called more than once.
func reservePorts(n int) (ports []int, release func(), err error) {
	if err := portBookReady(); err != nil {
		return nil, nil, err
	}
	giveBack := func() {
		for _, p := range ports {
			releasePort(p)
		}
	}
	for len(ports) < n {
		p, err := takePort()
		if err != nil {
			giveBack()
			return nil, nil, err
		}
		ports = append(ports, p)
	}
	afterPortsReserved(append([]int(nil), ports...))
	var once sync.Once
	return ports, func() { once.Do(giveBack) }, nil
}

// reservePort reserves one port; see reservePorts.
func reservePort() (int, func(), error) {
	ports, release, err := reservePorts(1)
	if err != nil {
		return 0, nil, err
	}
	return ports[0], release, nil
}

// takePort reserves the next candidate port that no runner has reserved and
// no program has bound.
func takePort() (int, error) {
	b := &portBook
	b.mu.Lock()
	defer b.mu.Unlock()
	tries := min(b.total, portTries)
	for range tries {
		p := portAt(b.next)
		b.next = (b.next + 1) % b.total
		if claimPortLocked(p) {
			return p, nil
		}
	}
	return 0, fmt.Errorf("no free port outside the system's automatic port range %d-%d in %d tries", b.autoLo, b.autoHi, tries)
}

// claimPort reserves the even port p if no runner has reserved it and no
// program has bound it.
func claimPort(p int) (bool, error) {
	if err := portBookReady(); err != nil {
		return false, err
	}
	portBook.mu.Lock()
	defer portBook.mu.Unlock()
	return claimPortLocked(p), nil
}

func claimPortLocked(p int) bool {
	b := &portBook
	if b.held[p] != nil || p == portDefault || p%2 != 0 {
		return false
	}
	token, err := holdToken(p)
	if err != nil {
		return false // another runner holds the reservation, or a program the token
	}
	if portBound(p) {
		token.close()
		return false
	}
	b.held[p] = token
	return true
}

func releasePort(p int) {
	b := &portBook
	b.mu.Lock()
	defer b.mu.Unlock()
	if token := b.held[p]; token != nil {
		delete(b.held, p)
		token.close()
	}
}

// tokenGreeting is what the token of port p writes to whoever connects to it.
func tokenGreeting(p int) string {
	return fmt.Sprintf("caravan conformance runner: port %d is reserved\n", p)
}

// portToken is the listener on p+1 that reserves port p. It greets each
// connection and keeps it open until the reservation ends, so that a runner
// waiting on it learns of the end at once.
type portToken struct {
	ln     net.Listener
	mu     sync.Mutex
	conns  []net.Conn
	closed bool
}

func holdToken(p int) (*portToken, error) {
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(p+1)))
	if err != nil {
		return nil, err
	}
	t := &portToken{ln: ln}
	go t.greet(tokenGreeting(p))
	return t, nil
}

func (t *portToken) greet(greeting string) {
	for {
		c, err := t.ln.Accept()
		if err != nil {
			return
		}
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			c.Close()
			return
		}
		t.conns = append(t.conns, c)
		t.mu.Unlock()
		_ = c.SetWriteDeadline(time.Now().Add(time.Second))
		_, _ = io.WriteString(c, greeting)
	}
}

// close ends the reservation: the token stops listening and every runner
// waiting on it reads the end of its connection.
func (t *portToken) close() {
	t.mu.Lock()
	t.closed = true
	conns := t.conns
	t.conns = nil
	t.mu.Unlock()
	_ = t.ln.Close()
	for _, c := range conns {
		_ = c.Close()
	}
}

// whileWaitingForPort is called when a case starts to wait for another
// runner's reservation of port p, once that runner has greeted it. Tests set
// it.
var whileWaitingForPort = func(p int) {}

// The backoff between attempts on a token whose holder said nothing a runner
// recognises: from tokenBackoffMin, doubling, to tokenBackoffMax. One attempt
// listens for the greeting for at most tokenSilence: a connection can be
// open on the dialling side only, when the token closed during its
// handshake, and then it stays silent until something is sent on it.
const (
	tokenBackoffMin = 5 * time.Millisecond
	tokenBackoffMax = 250 * time.Millisecond
	tokenSilence    = 250 * time.Millisecond
)

// reserveDefaultPort reserves portDefault for one process case, until release
// is called, by holding its token on portDefault+1. A case that needs
// portDefault never runs without the reservation.
//
// While another program holds the token, the case keeps trying, until
// deadline, the one deadline for the whole reservation:
//
//   - The holder greets as a runner's token does: the case waits for the
//     connection to end, which the holder's release ends, and tries again at
//     once.
//   - The holder writes anything else: it is not a runner, and will not give
//     the token up as one does. The case fails at once.
//   - Anything else (a refused connection, a reset, an end before the full
//     greeting, silence for tokenSilence) is ambiguous: a runner's token
//     that is closing, or paused, does that too. The case tries again after
//     a backoff.
//
// At deadline, the case fails, saying only that the token could not be
// reserved.
func reserveDefaultPort(deadline time.Time) (release func(), err error) {
	p := portDefault
	token := net.JoinHostPort("127.0.0.1", strconv.Itoa(p+1))
	backoff := tokenBackoffMin
	expired := func() bool { return !time.Now().Before(deadline) }
	timedOut := fmt.Errorf("port %d, which reserves port %d for this case, could not be reserved within the case's wait", p+1, p)
	for {
		// The deadline is checked before each attempt, and again after one
		// that took the token: a reservation taken late is given back.
		if expired() {
			return nil, timedOut
		}
		if t, err := holdToken(p); err == nil {
			if expired() {
				t.close()
				return nil, timedOut
			}
			return t.close, nil
		}
		greeted := false
		if c, err := (&net.Dialer{Deadline: deadline}).Dial("tcp4", token); err == nil {
			var other []byte
			listen := time.Now().Add(tokenSilence)
			if deadline.Before(listen) {
				listen = deadline
			}
			greeted, other = readGreeting(c, tokenGreeting(p), listen)
			if other != nil {
				c.Close()
				return nil, fmt.Errorf("port %d, which reserves port %d for this case, is held by a program that is not a conformance runner: it answered %q", p+1, p, other)
			}
			if greeted {
				whileWaitingForPort(p)
				_ = c.SetReadDeadline(deadline)
				_, _ = io.Copy(io.Discard, c)
			}
			c.Close()
		}
		if greeted {
			backoff = tokenBackoffMin
			continue
		}
		pause := min(backoff, time.Until(deadline))
		if pause > 0 {
			time.Sleep(pause)
		}
		backoff = min(2*backoff, tokenBackoffMax)
	}
}

// readGreeting reads from c until it has read want, or the bytes read stop
// being the start of want, or the connection ends, or until. It reports
// whether c greeted with want, and returns the bytes read when they are not
// the start of want.
func readGreeting(c net.Conn, want string, until time.Time) (greeted bool, other []byte) {
	_ = c.SetReadDeadline(until)
	got := make([]byte, 0, len(want))
	buf := make([]byte, len(want))
	for len(got) < len(want) {
		n, err := c.Read(buf[:len(want)-len(got)])
		got = append(got, buf[:n]...)
		if string(got) != want[:len(got)] {
			return false, got
		}
		if err != nil {
			return false, nil
		}
	}
	return true, nil
}

// portAt returns the even port of the i-th candidate pair.
func portAt(i int) int {
	for _, s := range portBook.spans {
		if n := s.pairs(); i >= n {
			i -= n
			continue
		}
		return s.lo + s.lo%2 + 2*i
	}
	panic("port index out of range")
}

// portBound reports whether a bind to p, on the wildcard or the loopback
// address, would fail for a child that does not ask to reuse addresses.
func portBound(p int) bool {
	for _, host := range []string{"0.0.0.0", "127.0.0.1"} {
		lc := net.ListenConfig{Control: exclusiveBind}
		ln, err := lc.Listen(context.Background(), "tcp4", net.JoinHostPort(host, strconv.Itoa(p)))
		if err != nil {
			return true
		}
		_ = ln.Close()
	}
	return false
}

package main

// The listening announcement. Every server the runner starts (a start-up pair
// provider, a --server-cmd or --pair server) writes it as the first line on
// standard output once the SDK has bound its socket, from the SDK's
// before-ready hook (startup-driver.md, "Server commands"); a process-mode
// fixture writes the same event. The runner opens no connection to the
// server's port before it has read the line and checked that it names the
// port the runner assigned, on 127.0.0.1 or 0.0.0.0 (decodeListening). While
// the server holds that port there, no other process can listen on it at
// 127.0.0.1, so every connection the runner opens after the line reaches
// the server and not another process.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// announcement reads a server's standard output, line by line, until its
// first non-blank line, which must be the listening event.
type announcement struct {
	mu      sync.Mutex
	decided bool
	done    chan struct{}
	port    int
	err     error
}

func newAnnouncement() *announcement { return &announcement{done: make(chan struct{})} }

// line takes one line the server wrote on standard output.
func (a *announcement) line(raw string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.decided {
		return
	}
	a.decided = true
	a.port, a.err = decodeListening(s)
	if a.err != nil {
		a.err = fmt.Errorf("the first line on standard output, %q, is not a listening announcement: %w", s, a.err)
	}
	close(a.done)
}

// decodeListening decodes {"event":"listening","address":"host:port","port":n}
// strictly and returns the port: one JSON object and nothing after it, each
// member once and no other, the port a JSON integer, the address host:port
// with the same port in decimal. The host is 127.0.0.1 or 0.0.0.0: the
// runner connects to 127.0.0.1, and a server bound at either holds the port
// there against every other listener (on a system that refuses a second
// listener at an address a wildcard bind covers, as Linux does). Another
// loopback address, such as 127.0.0.2 or ::1, is not reached by the runner's
// connections, so another process could answer them.
func decodeListening(s string) (int, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return 0, errors.New("not one JSON object")
	}
	members := map[string]any{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return 0, errors.New("not one JSON object")
		}
		key := tok.(string) // inside an object, Token gives keys as strings
		if _, seen := members[key]; seen {
			return 0, fmt.Errorf("member %q appears twice", key)
		}
		if members[key], err = dec.Token(); err != nil {
			return 0, errors.New("not one JSON object")
		}
		if _, nested := members[key].(json.Delim); nested {
			return 0, fmt.Errorf("member %q is not a string or a number", key)
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return 0, errors.New("not one JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return 0, errors.New("something follows the JSON object")
	}
	if len(members) != 3 {
		return 0, errors.New(`it needs exactly "event", "address" and "port"`)
	}
	if members["event"] != "listening" {
		return 0, fmt.Errorf("event %v is not listening", members["event"])
	}
	num, ok := members["port"].(json.Number)
	port, err := strconv.Atoi(string(num))
	if !ok || err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("port %v is not a port number", members["port"])
	}
	address, ok := members["address"].(string)
	if !ok {
		return 0, fmt.Errorf(`address %v is not "host:port"`, members["address"])
	}
	host, addressPort, err := net.SplitHostPort(address)
	if err != nil {
		return 0, fmt.Errorf(`address %s is not "host:port": %w`, address, err)
	}
	if addressPort != strconv.Itoa(port) {
		return 0, fmt.Errorf("address %s names another port than %d", address, port)
	}
	if host != "127.0.0.1" && host != "0.0.0.0" {
		return 0, fmt.Errorf("address %s is not on 127.0.0.1 or 0.0.0.0, where the runner's connections to 127.0.0.1 reach the server", address)
	}
	return port, nil
}

// wait waits for the announcement and checks it names want. It fails at once
// when the server exits first (exited closes only after every line the server
// wrote has been handed to line), and at the deadline.
func (a *announcement) wait(what string, want int, deadline time.Time, exited <-chan struct{}, status func() string) error {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-a.done:
	case <-exited:
		select {
		case <-a.done:
		default:
			return fmt.Errorf("the %s exited (%s) before it announced listening", what, status())
		}
	case <-timer.C:
		return fmt.Errorf("the %s announced no listening on standard output within the start-up wait", what)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return fmt.Errorf("%s: %w", what, a.err)
	}
	if a.port != want {
		return fmt.Errorf("the %s announced listening on port %d, not the assigned port %d", what, a.port, want)
	}
	return nil
}

// stillRunning fails a case whose server exited before the case ended.
func stillRunning(what string, exited <-chan struct{}, status func() string) error {
	select {
	case <-exited:
		return fmt.Errorf("the %s exited (%s) before the case ended", what, status())
	default:
		return nil
	}
}

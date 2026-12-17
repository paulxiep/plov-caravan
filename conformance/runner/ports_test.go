package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
)

// TestHelperPortChild is not a test: when the port tests start this binary
// with --port-role, it acts as a child or as another runner.
func TestHelperPortChild(t *testing.T) {
	args := map[string]string{}
	for i, a := range os.Args {
		if strings.HasPrefix(a, "--port-") && i+1 < len(os.Args) {
			args[a] = os.Args[i+1]
		}
	}
	role := args["--port-role"]
	if role == "" {
		t.Skip("helper process only")
	}
	os.Exit(portHelper(role, args))
}

func portHelper(role string, args map[string]string) int {
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// Another runner holds what it reserved until its stdin is closed.
	holdUntilStdinCloses := func() { _, _ = io.Copy(io.Discard, os.Stdin) }
	switch role {
	case "bind":
		// A child binding the port it was given, as an SDK that does not ask
		// to reuse addresses would.
		lc := net.ListenConfig{Control: exclusiveBind}
		ln, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:"+os.Getenv("PORT"))
		if err != nil {
			return fail(err)
		}
		ln.Close()
		fmt.Println("bound")
		return 0
	case "claim":
		p, err := strconv.Atoi(args["--port-number"])
		if err != nil {
			return fail(err)
		}
		ok, err := claimPort(p)
		if err != nil {
			return fail(err)
		}
		if !ok {
			fmt.Println("taken")
			return 0
		}
		fmt.Println("claimed")
		holdUntilStdinCloses()
		return 0
	case "reserve":
		start, err1 := strconv.Atoi(args["--port-start"])
		count, err2 := strconv.Atoi(args["--port-count"])
		if err1 != nil || err2 != nil {
			return fail(fmt.Errorf("bad arguments %v", args))
		}
		portStart = func(int) int { return start }
		var got []string
		for range count {
			p, _, err := reservePort()
			if err != nil {
				return fail(err)
			}
			got = append(got, strconv.Itoa(p))
		}
		fmt.Println(strings.Join(got, " "))
		holdUntilStdinCloses()
		return 0
	case "idle":
		// A server that never binds its port and keeps running.
		time.Sleep(time.Hour)
		return 0
	case "hold-default":
		// Another runner's case on the default port: it reserves the port,
		// holds it as a case expecting no socket does, and keeps both until
		// its stdin is closed.
		release, err := reserveDefaultPort(time.Now().Add(10 * time.Second))
		if err != nil {
			return fail(fmt.Errorf("reserve: %w", err))
		}
		defer release()
		ln, err := net.Listen("tcp", "0.0.0.0:8080")
		if err != nil {
			return fail(err)
		}
		defer ln.Close()
		fmt.Println("held")
		holdUntilStdinCloses()
		return 0
	}
	if mode, ok := strings.CutPrefix(role, "wire-"); ok {
		// The reference server, as the wire runner's --server-cmd starts one.
		token := os.Getenv("CARAVAN_RPC_SHARED_SECRET")
		maxBody, err := strconv.ParseInt(os.Getenv("CARAVAN_RPC_MAX_BODY_BYTES"), 10, 64)
		if err != nil {
			return fail(err)
		}
		downstream := wire.NewClient(wire.ClientConfig{BaseURL: os.Getenv("CARAVAN_CONFORMANCE_DOWNSTREAM_URL"), Token: token})
		srv, err := peer.NewConformanceServer(wire.ServerConfig{AuthMode: wire.AuthBearer, SharedToken: token, MaxBodyBytes: maxBody}, downstream)
		if err != nil {
			return fail(err)
		}
		return serveForRunner(mode, os.Getenv("CARAVAN_RPC_BIND_ADDR"), srv)
	}
	return fail(fmt.Errorf("unknown role %q", role))
}

// serveForRunner is a server child's side of the runner's server-command
// protocol: bind addr as an SDK that does not ask to reuse addresses would,
// announce listening on stdout, serve srv. Every mode but "serve" breaks
// one part of it on purpose:
//
//	late-broken  binds as soon as addr is free (another process held it), and answers every RPC 500
//	no-announce  never announces
//	malformed    writes another line first
//	wrong-port   announces a port other than the one it bound
//	elsewhere    announces an address 127.0.0.1 does not reach
//	other-loopback  binds 127.0.0.2 at the port it was given, announces that
//	             truthfully, and answers every RPC 500
//	unhealthy    announces, then never answers
//	break:<spec> replaces answers (breakAnswers)
//	count-early  serves at once and announces after a pause, then writes to
//	             CARAVAN_TEST_EARLY_FILE how many connections came before
func serveForRunner(mode, addr string, srv http.Handler) int {
	if spec, ok := strings.CutPrefix(mode, "break:"); ok {
		srv = breakAnswers(srv, spec)
	}
	if mode == "other-loopback" {
		if _, port, err := net.SplitHostPort(addr); err == nil {
			addr = net.JoinHostPort("127.0.0.2", port)
		}
	}
	lc := net.ListenConfig{Control: exclusiveBind}
	ln, err := lc.Listen(context.Background(), "tcp4", addr)
	if mode == "late-broken" || mode == "other-loopback" {
		for deadline := time.Now().Add(5 * time.Second); err != nil && time.Now().Before(deadline); {
			time.Sleep(10 * time.Millisecond)
			ln, err = lc.Listen(context.Background(), "tcp4", addr)
		}
		reference := srv
		srv = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == wire.HealthPath {
				reference.ServeHTTP(w, r)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		})
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	port := ln.Addr().(*net.TCPAddr).Port
	announce := func(address string, port int) {
		line, _ := json.Marshal(map[string]any{"event": "listening", "address": address, "port": port})
		fmt.Println(string(line))
	}
	server := &http.Server{Handler: srv}
	switch mode {
	case "no-announce":
	case "malformed":
		fmt.Println("serving")
		announce(ln.Addr().String(), port)
	case "wrong-port":
		announce(net.JoinHostPort("127.0.0.1", strconv.Itoa(port+1)), port+1)
	case "elsewhere":
		announce(net.JoinHostPort("192.0.2.1", strconv.Itoa(port)), port)
	case "unhealthy":
		announce(ln.Addr().String(), port)
		time.Sleep(time.Hour)
		return 0
	case "count-early":
		var early atomic.Int64
		var announced atomic.Bool
		server.ConnState = func(_ net.Conn, s http.ConnState) {
			if s == http.StateNew && !announced.Load() {
				early.Add(1)
			}
		}
		go func() {
			// The window in which a runner that did not wait would connect.
			time.Sleep(500 * time.Millisecond)
			announced.Store(true)
			_ = os.WriteFile(os.Getenv("CARAVAN_TEST_EARLY_FILE"), []byte(strconv.FormatInt(early.Load(), 10)), 0o600)
			announce(ln.Addr().String(), port)
		}()
	default:
		announce(ln.Addr().String(), port)
	}
	_ = server.Serve(ln)
	return 1
}

func portHelperCmd(role string, extra ...string) []string {
	return append([]string{os.Args[0], "-test.run=^TestHelperPortChild$", "--", "--port-role", role}, extra...)
}

// heldHelper is a helper process that holds what it reserved until stop.
type heldHelper struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	line   string
}

// launchHeldHelper starts the helper; readLine then waits for its line.
func launchHeldHelper(t *testing.T, argv []string) *heldHelper {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h := &heldHelper{cmd: cmd, stdin: stdin, stdout: bufio.NewReader(stdout)}
	t.Cleanup(h.stop)
	return h
}

func (h *heldHelper) readLine(t *testing.T) {
	t.Helper()
	line, err := h.stdout.ReadString('\n')
	if err != nil {
		t.Fatalf("helper %v wrote no line: %v", h.cmd.Args, err)
	}
	h.line = strings.TrimSpace(line)
}

func startHeldHelper(t *testing.T, argv []string) *heldHelper {
	t.Helper()
	h := launchHeldHelper(t, argv)
	h.readLine(t)
	return h
}

func (h *heldHelper) stop() {
	_ = h.stdin.Close()
	_ = h.cmd.Wait()
}

// systemAutomaticRange reads the range from which Linux picks ports by itself,
// independently of the runner's own reading.
func systemAutomaticRange(t *testing.T) (int, int) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the automatic port range is read from Linux only")
	}
	raw, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range")
	if err != nil {
		t.Skip(err)
	}
	var lo, hi int
	if _, err := fmt.Sscan(string(raw), &lo, &hi); err != nil {
		t.Fatal(err)
	}
	return lo, hi
}

func TestCandidatePorts(t *testing.T) {
	low := portSpan{1024, 19999}
	for _, tc := range []struct {
		lo, hi    int
		want      []portSpan
		preferred int
	}{
		{32768, 60999, []portSpan{{20000, 32767}, {61000, 65535}, low}, 6384 + 2268}, // Linux's default
		{49152, 65535, []portSpan{{20000, 49151}, low}, 14576},                       // the IANA dynamic range
		{40000, 40001, []portSpan{{20000, 39999}, {40002, 65535}, low}, 10000 + 12767},
		{1024, 19999, []portSpan{{20000, 65535}}, 22768},
		// Everything from 20000 up automatic: the ports below it are used.
		{20000, 65535, []portSpan{low}, 0},
		{10000, 65535, []portSpan{{1024, 9999}}, 0},
		{1024, 65535, nil, 0},
	} {
		got, preferred := candidatePorts(tc.lo, tc.hi)
		if !slices.Equal(got, tc.want) || preferred != tc.preferred {
			t.Errorf("automatic %d-%d: got %v (%d preferred pairs), want %v (%d)", tc.lo, tc.hi, got, preferred, tc.want, tc.preferred)
		}
	}
	// A pair is an even port and the odd one above it, its token.
	for _, tc := range []struct {
		s    portSpan
		want int
	}{{portSpan{20000, 20001}, 1}, {portSpan{20001, 20002}, 0}, {portSpan{20001, 20004}, 1}, {portSpan{20000, 20000}, 0}} {
		if got := tc.s.pairs(); got != tc.want {
			t.Errorf("%v has %d pairs, want %d", tc.s, got, tc.want)
		}
	}
}

// Every port the runner gives a child lies where the system never hands out a
// port by itself. A port taken with port 0 always lies inside that range.
func TestReservedPortsLieOutsideTheAutomaticRange(t *testing.T) {
	lo, hi := systemAutomaticRange(t)
	for range 20 {
		ports, release, err := allocatePorts("{port}", "{port2}")
		if err != nil {
			t.Fatal(err)
		}
		for ph, s := range ports {
			if p, _ := strconv.Atoi(s); p >= lo && p <= hi {
				t.Errorf("%s is %d, inside the automatic range %d-%d: the system may hand it to another process before the child binds it", ph, p, lo, hi)
			}
		}
		release()
	}
}

// Between the runner's choice and the child's bind, another process asks the
// system for ports, as one did in a failed run. Run with the automatic
// range narrowed to two ports (docker run --sysctl
// net.ipv4.ip_local_port_range="40000 40001"), the other process takes every
// port the system can hand out, and a port chosen with port 0 is lost every
// time.
func TestChildBindsItsPortWhileOthersTakeAutomaticPorts(t *testing.T) {
	ports, release, err := allocatePorts("{port}")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	port := ports["{port}"]

	var taken []net.Listener
	defer func() {
		for _, ln := range taken {
			ln.Close()
		}
	}()
	for len(taken) < 64 {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			break // the automatic range is used up
		}
		taken = append(taken, ln)
		if got := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port); got == port {
			t.Errorf("the system handed port %s, chosen for a child, to another process", port)
		}
	}

	argv := portHelperCmd("bind")
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "PORT="+port)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the child could not bind port %s, which the runner gave it: %v\n%s", port, err, out)
	}
}

// A port one runner has reserved is not given out by another, although
// nothing is bound to it, until the first runner gives it up or exits.
func TestPortReservationExcludesOtherRunners(t *testing.T) {
	port, release, err := reservePort()
	if err != nil {
		t.Fatal(err)
	}
	arg := strconv.Itoa(port)
	if h := startHeldHelper(t, portHelperCmd("claim", "--port-number", arg)); h.line != "taken" {
		t.Fatalf("another runner could reserve port %d, which this runner holds: %q", port, h.line)
	}
	release()

	other := startHeldHelper(t, portHelperCmd("claim", "--port-number", arg))
	if other.line != "claimed" {
		t.Fatalf("another runner could not reserve port %d once it was given up: %q", port, other.line)
	}
	if portBound(port) {
		t.Fatalf("port %d is bound: the test needs it free", port)
	}
	if ok, err := claimPort(port); err != nil || ok {
		t.Fatalf("reserved port %d held by another runner: %v, %v", port, ok, err)
	}
	other.stop()
	ok, err := claimPort(port)
	if err != nil || !ok {
		t.Fatalf("port %d still held after the other runner exited: %v, %v", port, ok, err)
	}
	releasePort(port)
}

// Runners started together, each searching from the same port, never hold
// the same port at once.
func TestPortReservationsInParallelRunners(t *testing.T) {
	const runners, each = 6, 25
	helpers := make([]*heldHelper, runners)
	for i := range helpers {
		helpers[i] = launchHeldHelper(t, portHelperCmd("reserve", "--port-start", "0", "--port-count", strconv.Itoa(each)))
	}
	owner := map[string]int{}
	for i, h := range helpers {
		h.readLine(t)
		ports := strings.Fields(h.line)
		if len(ports) != each {
			t.Fatalf("runner %d reserved %q", i, h.line)
		}
		for _, p := range ports {
			if j, dup := owner[p]; dup {
				t.Errorf("runners %d and %d both hold port %s", j, i, p)
			}
			owner[p] = i
		}
	}
}

// Reservations are made in the port space, not in a file: runners with
// different temporary directories still exclude each other, and write
// nothing there.
func TestPortReservationsIgnoreTheTemporaryDirectory(t *testing.T) {
	dirs := []string{t.TempDir(), t.TempDir()}
	var held []string
	for _, dir := range dirs {
		t.Setenv("TMPDIR", dir)
		held = append(held, startHeldHelper(t, portHelperCmd("reserve", "--port-start", "0", "--port-count", "1")).line)
	}
	if held[0] == held[1] {
		t.Errorf("runners with different temporary directories both hold port %s", held[0])
	}
	for _, dir := range dirs {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Errorf("a runner left %v in its temporary directory (%v)", entries, err)
		}
	}
}

// churnAutomaticPorts keeps taking automatic ports until the test ends, as
// other processes on a busy machine do: it holds the last 32 it was given and
// gives up the oldest for each new one. Listeners only: connections would
// leave ports in TIME_WAIT for other tests to run out of.
func churnAutomaticPorts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		var ring []net.Listener
		defer func() {
			for _, ln := range ring {
				ln.Close()
			}
		}()
		for ctx.Err() == nil {
			if ln, err := net.Listen("tcp4", "127.0.0.1:0"); err == nil {
				ring = append(ring, ln)
			}
			if len(ring) > 32 {
				ring[0].Close()
				ring = ring[1:]
			}
		}
	}()
}

// Both runners' children, started at once while other processes take ports.
func TestRunnersInParallel(t *testing.T) {
	churnAutomaticPorts(t)
	pair := repositoryPairCases(t)["pair-token-from-settings"]
	serve := ProcessCase{
		ID: "serve", Entry: "serve", Settings: map[string]string{"PORT": "{port}"},
		Steps:  []Step{{Observe: "health", Status: 503}, {Signal: "SIGTERM"}},
		Expect: ProcessExpect{Exit: intp(0), MainEntered: boolp(false), Bound: strp("{port}")},
	}
	suite, err := peer.LoadVectorSuite("../vectors/wire-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	wireServer := strings.Join(portHelperCmd("wire-server"), " ")
	for i := range 6 {
		t.Run(fmt.Sprintf("pair %d", i), func(t *testing.T) {
			t.Parallel()
			if err := runPairCase(pairHelper("provider-serve"), pairHelper("caller-honest"), pair, 10*time.Second); err != nil {
				t.Fatal(err)
			}
		})
		t.Run(fmt.Sprintf("process %d", i), func(t *testing.T) {
			t.Parallel()
			if err := runProcessCase(helperCmd(), serve, 10*time.Second); err != nil {
				t.Fatal(err)
			}
		})
	}
	for i := range 2 {
		t.Run(fmt.Sprintf("server-cmd %d", i), func(t *testing.T) {
			t.Parallel()
			if err := runServerCmd(suite, wireServer, 10*time.Second, nil, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// occupyReservedPorts binds every port a reservation gives out, on the
// wildcard address, before the child starts: a program that chose that port
// number itself.
func occupyReservedPorts(t *testing.T) {
	saved := afterPortsReserved
	t.Cleanup(func() { afterPortsReserved = saved })
	afterPortsReserved = func(ports []int) {
		for _, p := range ports {
			ln, err := net.Listen("tcp4", "0.0.0.0:"+strconv.Itoa(p))
			if err != nil {
				t.Errorf("occupy port %d: %v", p, err)
				continue
			}
			t.Cleanup(func() { ln.Close() })
		}
	}
}

// A child that cannot bind the port it was given fails the case, with the
// child's own reason, in every mode: the runner neither retries nor moves the
// child to another port.
func TestChildThatCannotBindItsPortFails(t *testing.T) {
	t.Run("process", func(t *testing.T) {
		occupyReservedPorts(t)
		pc := ProcessCase{
			ID: "occupied", Entry: "serve", Settings: map[string]string{"PORT": "{port}"},
			Steps:  []Step{{Signal: "SIGTERM"}},
			Expect: ProcessExpect{Exit: intp(0), MainEntered: boolp(false), Bound: strp("{port}")},
		}
		err := runProcessCase(helperCmd(), pc, 5*time.Second)
		if err == nil || !strings.Contains(err.Error(), `before event "listening"`) || !strings.Contains(err.Error(), "address already in use") {
			t.Fatalf("expected the child's bind failure, got %v", err)
		}
	})
	t.Run("pair", func(t *testing.T) {
		occupyReservedPorts(t)
		pc := repositoryPairCases(t)["pair-token-from-settings"]
		err := runPairCase(pairHelper("provider-serve"), pairHelper("caller-honest"), pc, 5*time.Second)
		if err == nil || !strings.Contains(err.Error(), "the provider exited (status 1) before it announced listening") || !strings.Contains(err.Error(), "address already in use") {
			t.Fatalf("expected the provider's bind failure, got %v", err)
		}
	})
	t.Run("server-cmd", func(t *testing.T) {
		occupyReservedPorts(t)
		suite, err := peer.LoadVectorSuite("../vectors/wire-v2.json")
		if err != nil {
			t.Fatal(err)
		}
		err = runServerCmd(suite, strings.Join(portHelperCmd("wire-server"), " "), 5*time.Second, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "the server exited (exit status 1) before it announced listening") {
			t.Fatalf("expected the server's failure to start, got %v", err)
		}
	})
}

func buildIndependentDriver(t *testing.T) string {
	t.Helper()
	driver := filepath.Join(t.TempDir(), "independent-driver")
	if out, err := exec.Command("go", "build", "-o", driver, "../testdata/independent_driver").CombinedOutput(); err != nil {
		t.Fatalf("build the independent driver: %v\n%s", err, out)
	}
	return driver
}

// occupyChildsPort serves the reference Conformance server, with token, on
// 127.0.0.1 at the first port of each reservation before the child starts.
// When briefly, it lets the port go after its first request or after 300 ms.
// It returns the number of requests it received.
func occupyChildsPort(t *testing.T, token string, maxBody int64, briefly bool) *atomic.Int64 {
	requests := new(atomic.Int64)
	saved := afterPortsReserved
	t.Cleanup(func() { afterPortsReserved = saved })
	afterPortsReserved = func(ports []int) {
		srv, err := peer.NewConformanceServer(wire.ServerConfig{AuthMode: wire.AuthBearer, SharedToken: token, MaxBodyBytes: maxBody}, nil)
		if err != nil {
			t.Errorf("occupant: %v", err)
			return
		}
		ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(ports[0]))
		if err != nil {
			t.Errorf("occupy port %d: %v", ports[0], err)
			return
		}
		occupant := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			if briefly {
				ln.Close()
			}
			srv.ServeHTTP(w, r)
		})}
		go occupant.Serve(ln)
		if briefly {
			time.AfterFunc(300*time.Millisecond, func() { ln.Close() })
		}
		t.Cleanup(func() { occupant.Close() })
	}
	return requests
}

// Another server answers on the child's port at 127.0.0.1 when the case
// starts. The child is broken on purpose (every RPC answers 500), and either
// binds its port as soon as the other server lets it go, or binds it at
// 127.0.0.2, beside the other server, and says so. The other server receives
// no request, and the case fails: on the child's own answers, or on its
// address.
func TestNothingReachesAnotherServerOnTheChildsPort(t *testing.T) {
	pc := repositoryPairCases(t)["pair-token-from-settings"]
	pairToken := pc.Provider.Settings["CARAVAN_RPC_TOKEN_CONFORMANCE"]
	const vectors = "../vectors/wire-v2.json"
	suite, err := peer.LoadVectorSuite(vectors)
	if err != nil {
		t.Fatal(err)
	}
	driver := buildIndependentDriver(t)
	for _, child := range []struct {
		mode    string
		briefly bool
		want    string
	}{
		{"late-broken", true, "500"},
		{"other-loopback", false, "is not on 127.0.0.1 or 0.0.0.0"},
	} {
		if child.mode == "other-loopback" && runtime.GOOS != "linux" {
			continue // only Linux routes all of 127.0.0.0/8 to the loopback interface
		}
		broken := strings.Join(portHelperCmd("wire-"+child.mode), " ")
		for _, tc := range []struct {
			name  string
			token string
			max   int64
			run   func() error
		}{
			{"start-up pair", pairToken, 0, func() error {
				return runPairCase(pairHelper("provider-"+child.mode), pairHelper("caller-honest"), pc, 10*time.Second)
			}},
			{"server-cmd", suite.SharedToken, suite.MaxBodyBytes, func() error {
				return runServerCmd(suite, broken, 10*time.Second, nil, nil)
			}},
			{"pair", suite.SharedToken, suite.MaxBodyBytes, func() error {
				return runPair(suite, vectors, "go:"+driver+"=go:"+broken, 10*time.Second, nil)
			}},
		} {
			t.Run(child.mode+" "+tc.name, func(t *testing.T) {
				requests := occupyChildsPort(t, tc.token, tc.max, child.briefly)
				err := tc.run()
				if n := requests.Load(); n != 0 {
					t.Fatalf("the other server received %d request(s) (case error: %v)", n, err)
				}
				if err == nil || !strings.Contains(err.Error(), child.want) {
					t.Fatalf("expected the case to fail with %q, got %v", child.want, err)
				}
			})
		}
	}
}

// No connection reaches a server's port before it announces listening: a
// server that serves at once and announces after a pause counts the
// connections that came before, and must count none.
func TestNoConnectionBeforeTheAnnouncement(t *testing.T) {
	const vectors = "../vectors/wire-v2.json"
	suite, err := peer.LoadVectorSuite(vectors)
	if err != nil {
		t.Fatal(err)
	}
	driver := buildIndependentDriver(t)
	counting := strings.Join(portHelperCmd("wire-count-early"), " ")
	pc := repositoryPairCases(t)["pair-token-from-settings"]
	for _, tc := range []struct {
		name string
		run  func(file string) error
	}{
		{"start-up pair", func(file string) error {
			counted := pc
			counted.Provider.Settings = map[string]string{"CARAVAN_TEST_EARLY_FILE": file}
			for k, v := range pc.Provider.Settings {
				counted.Provider.Settings[k] = v
			}
			return runPairCase(pairHelper("provider-count-early"), pairHelper("caller-honest"), counted, 10*time.Second)
		}},
		{"server-cmd", func(file string) error {
			t.Setenv("CARAVAN_TEST_EARLY_FILE", file)
			return runServerCmd(suite, counting, 10*time.Second, nil, nil)
		}},
		{"pair", func(file string) error {
			t.Setenv("CARAVAN_TEST_EARLY_FILE", file)
			return runPair(suite, vectors, "go:"+driver+"=go:"+counting, 10*time.Second, nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "early")
			if err := tc.run(file); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != "0" {
				t.Fatalf("%s connection(s) reached the server before it announced listening", got)
			}
		})
	}
}

// A server that does not announce, or announces wrongly, fails the case with
// that reason, and there is no fallback.
func TestServerAnnouncementIsRequired(t *testing.T) {
	suite, err := peer.LoadVectorSuite("../vectors/wire-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ mode, want string }{
		{"no-announce", "the server announced no listening on standard output within the start-up wait"},
		{"malformed", `the first line on standard output, "serving", is not a listening announcement`},
		{"wrong-port", "not the assigned port"},
		{"elsewhere", "is not on 127.0.0.1 or 0.0.0.0"},
	} {
		t.Run("server-cmd "+tc.mode, func(t *testing.T) {
			err := runServerCmd(suite, strings.Join(portHelperCmd("wire-"+tc.mode), " "), time.Second, nil, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
	t.Run("start-up pair no-announce", func(t *testing.T) {
		pc := repositoryPairCases(t)["pair-token-from-settings"]
		err := runPairCase(pairHelper("provider-no-announce"), pairHelper("caller-honest"), pc, time.Second)
		if err == nil || !strings.Contains(err.Error(), "the provider announced no listening") {
			t.Fatalf("expected the missing announcement, got %v", err)
		}
	})
}

func TestListeningAnnouncementDecoding(t *testing.T) {
	for _, line := range []string{
		`{"event":"listening","address":"0.0.0.0:20000","port":20000}`,
		`{"event":"listening","address":"127.0.0.1:20000","port":20000}`,
		` {"event":"listening","port":20000,"address":"127.0.0.1:20000"}`,
	} {
		if p, err := decodeListening(line); err != nil || p != 20000 {
			t.Errorf("%s: %d, %v", line, p, err)
		}
	}
	for _, line := range []string{
		`serving`,
		`{"event":"listening","address":"127.0.0.1:20000","port":20000} {}`,
		`{"event":"ready","address":"127.0.0.1:20000","port":20000}`,
		`{"event":"listening","address":"127.0.0.1:20000","port":"20000"}`,
		`{"event":"listening","address":"127.0.0.1:20000","port":20000.5}`,
		`{"event":"listening","address":"127.0.0.1:20002","port":20000}`,
		`{"event":"listening","address":"localhost:20000","port":20000}`,
		`{"event":"listening","address":"192.0.2.1:20000","port":20000}`,
		`{"event":"listening","port":20000}`,
		`{"event":"listening","address":"127.0.0.1:20000","port":20000,"pid":1}`,
		`{"event":"listening","address":"127.0.0.1:20000","port":20000}}`,
		`{"event":"listening","address":"127.0.0.1:20000","port":20000}]`,
		`{"event":"listening","address":"[127.0.0.1:20000","port":20000}`,
		`{"event":"listening","address":"127.0.0.1]:20000","port":20000}`,
		`{"event":"listening","address":"127.0.0.1:20000","port":9000,"port":20000}`,
		`{"event":"listening","address":"127.0.0.1:20000","port":20000,"port":20000}`,
		`{"event":"listening","address":"127.0.0.1:020000","port":20000}`,
		`{"event":"listening","address":"127.0.0.2:20000","port":20000}`,
		`{"event":"listening","address":"[::1]:20000","port":20000}`,
		`{"event":"listening","address":"[::]:20000","port":20000}`,
		`{"event":"listening","address":":::20000","port":20000}`,
		`{"event":"listening","address":{},"port":20000}`,
		`{"event":"listening","address":"127.0.0.1:20000","port":20000,}`,
	} {
		if _, err := decodeListening(line); err == nil {
			t.Errorf("accepted %s", line)
		}
	}
}

// Cases on the default port, 8080.
func defaultBindCase() ProcessCase {
	return ProcessCase{
		ID: "default-bind", Entry: "serve", Settings: map[string]string{},
		Steps:  []Step{{Observe: "health", Status: 503}, {Signal: "SIGTERM"}},
		Expect: ProcessExpect{Exit: intp(0), MainEntered: boolp(false), Bound: strp("8080")},
	}
}

func guardCase() ProcessCase {
	return ProcessCase{
		ID: "guard", Entry: "main", Settings: map[string]string{},
		Steps:  []Step{{Wait: "main-entered"}, {Control: "main-return"}},
		Expect: ProcessExpect{Exit: intp(0), MainEntered: boolp(true)},
	}
}

func onWaitForPort(t *testing.T, f func(int)) {
	saved := whileWaitingForPort
	t.Cleanup(func() { whileWaitingForPort = saved })
	whileWaitingForPort = f
}

// A case on the default port waits while another runner's case holds it, and
// then passes.
func TestDefaultPortCaseWaitsForAnotherRunner(t *testing.T) {
	waiting := make(chan struct{}, 1)
	onWaitForPort(t, func(int) {
		select {
		case waiting <- struct{}{}:
		default:
		}
	})
	other := startHeldHelper(t, portHelperCmd("hold-default"))
	if other.line != "held" {
		t.Fatalf("the other runner could not hold port 8080: %q", other.line)
	}
	done := make(chan error, 1)
	go func() { done <- runProcessCase(helperCmd(), defaultBindCase(), 10*time.Second) }()
	select {
	case <-waiting:
	case err := <-done:
		t.Fatalf("the case did not wait for the other runner: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the case neither waited nor ended")
	}
	other.stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Cases holding the default port and cases expecting their child to bind it,
// all at once, in both orders.
func TestDefaultPortCasesInParallel(t *testing.T) {
	for i := range 4 {
		t.Run(fmt.Sprintf("guard %d", i), func(t *testing.T) {
			t.Parallel()
			if err := runProcessCase(helperCmd(), guardCase(), 20*time.Second); err != nil {
				t.Fatal(err)
			}
		})
		t.Run(fmt.Sprintf("default bind %d", i), func(t *testing.T) {
			t.Parallel()
			if err := runProcessCase(helperCmd(), defaultBindCase(), 20*time.Second); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// holdTokenPort listens on 8081 as a program that is not a runner, and does
// with each connection what serve says.
func holdTokenPort(t *testing.T, serve func(net.Conn)) {
	ln, err := net.Listen("tcp4", "127.0.0.1:8081")
	if err != nil {
		t.Skipf("port 8081 is in use: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			serve(c)
		}
	}()
}

// A program on 8081 that answers anything but a runner's greeting is not a
// runner: the case on 8080 fails at once, saying so, and does not run.
func TestDefaultPortCaseFailsOnAnotherProgramsAnswer(t *testing.T) {
	holdTokenPort(t, func(c net.Conn) {
		_, _ = io.WriteString(c, "HTTP/1.1 400 Bad Request\r\n\r\n")
		c.Close()
	})
	start := time.Now()
	err := runProcessCase(helperCmd(), defaultBindCase(), 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "is held by a program that is not a conformance runner") {
		t.Fatalf("expected the case to fail on the answer from 8081, got %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the case took %s to fail", took)
	}
}

// A program on 8081 whose answers are ambiguous (silence, or an end before
// any greeting) may be a runner that is slow to give the token up: the case
// waits for it until its deadline, then fails, saying only that 8081 could not
// be reserved, and does not run.
func TestDefaultPortCaseWaitsOutAnAmbiguousHolder(t *testing.T) {
	for _, tc := range []struct {
		name  string
		serve func(net.Conn)
	}{
		{"silent", func(c net.Conn) { t.Cleanup(func() { c.Close() }) }},
		{"closes at once", func(c net.Conn) { c.Close() }},
		{"part of the greeting, then closes", func(c net.Conn) {
			_, _ = io.WriteString(c, tokenGreeting(portDefault)[:10])
			c.Close()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			holdTokenPort(t, tc.serve)
			const wait = time.Second
			start := time.Now()
			err := runProcessCase(helperCmd(), defaultBindCase(), wait)
			took := time.Since(start)
			if err == nil || !strings.Contains(err.Error(), "port 8081, which reserves port 8080 for this case, could not be reserved within the case's wait") {
				t.Fatalf("expected the reservation to time out, got %v", err)
			}
			if strings.Contains(err.Error(), "not a conformance runner") {
				t.Fatalf("an ambiguous holder was taken for another program: %v", err)
			}
			if took < wait || took > wait+tokenBackoffMax+time.Second {
				t.Fatalf("the case failed after %s, for a wait of %s", took, wait)
			}
		})
	}
}

// One deadline bounds the whole reservation, however short.
func TestDefaultPortReservationKeepsItsDeadline(t *testing.T) {
	holdTokenPort(t, func(c net.Conn) { t.Cleanup(func() { c.Close() }) })
	start := time.Now()
	release, err := reserveDefaultPort(start.Add(100 * time.Millisecond))
	if err == nil {
		release()
		t.Fatal("reserved 8080 while 8081 was held")
	}
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("a 100 ms reservation took %s", took)
	}
}

// Runners alone, many at once, each reserving 8080 and binding it at once:
// every reservation succeeds, and no two overlap. A runner never stalls on a
// connection the token closed during its handshake (tokenSilence): together
// the 240 reservations take well under a second, unless the host is loaded.
func TestDefaultPortReservationsAmongRunners(t *testing.T) {
	began := time.Now()
	var failed, busy atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 8 {
		wg.Go(func() {
			<-start
			for range 30 {
				release, err := reserveDefaultPort(time.Now().Add(20 * time.Second))
				if err != nil {
					failed.Add(1)
					continue
				}
				if ln, err := net.Listen("tcp4", "127.0.0.1:8080"); err != nil {
					busy.Add(1)
				} else {
					ln.Close()
				}
				release()
			}
		})
	}
	close(start)
	wg.Wait()
	if failed.Load() != 0 || busy.Load() != 0 {
		t.Fatalf("%d reservations failed, %d found 8080 bound", failed.Load(), busy.Load())
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Fatalf("the reservations took %s", took)
	}
}

// A process fixture's lines are decoded as written: a member written twice is
// refused before anything reads the line, every listening event is the strict
// announcement, and a fixture announces once. An event the runner does not
// know is kept.
func TestProcessEventsAreDecodedAsWritten(t *testing.T) {
	const good = `{"event":"listening","address":"0.0.0.0:{port}","port":{port}}`
	bound := ProcessCase{
		ID: "listen", Entry: "serve",
		Steps:  []Step{{Observe: "health", Status: 503}, {Signal: "SIGTERM"}},
		Expect: ProcessExpect{Exit: intp(0), MainEntered: boolp(false), Bound: strp("{port}")},
	}
	for _, tc := range []struct {
		name, lines string
		guard       bool
		want        string // "" when the case passes
	}{
		{"as it should be", good, false, ""},
		{"an unknown event first", `{"event":"extra","x":[1]}` + "\n" + good, false, ""},
		{"port twice", `{"event":"listening","port":42,"address":"0.0.0.0:{port}","port":{port}}`, false, `member "port" appears twice`},
		{"event twice", `{"event":"listening","event":"listening","address":"0.0.0.0:{port}","port":{port}}`, false, `member "event" appears twice`},
		{"address twice", `{"event":"listening","address":"127.0.0.2:42","address":"0.0.0.0:{port}","port":{port}}`, false, `member "address" appears twice`},
		{"a listening event hidden by a second event member", `{"event":"listening","event":"extra","port":42,"address":"127.0.0.2:42"}` + "\n" + good, false, `member "event" appears twice`},
		{"a malformed second announcement", good + "\n" + `{"event":"listening","address":"0.0.0.0:42","port":999,"port":42}`, false, "appears twice"},
		{"a valid second announcement", good + "\n" + good, false, "announced listening a second time"},
		{"a listening event with another field", `{"event":"listening","address":"0.0.0.0:{port}","port":{port},"pid":1}`, false, "listening event"},
		{"something after the object", good + ` {}`, false, "something follows the JSON object"},
		{"no socket, an unknown event", `{"event":"extra"}`, true, ""},
		{"no socket, a listening event hidden by a second event member", `{"event":"listening","address":"127.0.0.1:42","port":42,"event":"extra"}`, true, `member "event" appears twice`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := bound
			if tc.guard {
				c = guardCase()
			}
			c.Settings = map[string]string{"CARAVAN_TEST_RAW_LINES": tc.lines}
			if !tc.guard {
				c.Settings["PORT"] = "{port}"
			}
			err := runProcessCase(helperCmd(), c, 5*time.Second)
			if tc.want == "" && err != nil {
				t.Fatal(err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

// A reservation of 8080 taken after the case's deadline is given back, and
// the case fails before its child starts.
func TestDefaultPortReservationTakenLateIsGivenBack(t *testing.T) {
	const wait = 150 * time.Millisecond
	owner, err := holdToken(portDefault)
	if err != nil {
		t.Skipf("port 8081 is in use: %v", err)
	}
	t.Cleanup(owner.close)
	// The waiting case is held up past its deadline at the moment the owner
	// gives the token up, as a scheduling pause would.
	onWaitForPort(t, func(int) {
		time.Sleep(2 * wait)
		owner.close()
	})
	err = runProcessCase(helperCmd(), defaultBindCase(), wait)
	if err == nil || !strings.Contains(err.Error(), "could not be reserved within the case's wait") {
		t.Fatalf("expected the reservation to time out, got %v", err)
	}
	if strings.Contains(err.Error(), "child stderr") {
		t.Fatalf("the child was started: %v", err)
	}
	again, err := holdToken(portDefault)
	if err != nil {
		t.Fatalf("the late reservation was kept: %v", err)
	}
	again.close()
}

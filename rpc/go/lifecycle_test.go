package caravanrpc_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/paulxiep/caravan/conformance/wire"
)

var (
	testProcOnce sync.Once
	testProcBin  string
	testProcDir  string
	testProcErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if testProcDir != "" {
		_ = os.RemoveAll(testProcDir)
	}
	os.Exit(code)
}

func getTestProcBin(t *testing.T) string {
	t.Helper()
	testProcOnce.Do(func() {
		dir, err := os.MkdirTemp("", "caravan-testproc-*")
		if err != nil {
			testProcErr = err
			return
		}
		testProcDir = dir

		goModBytes, err := os.ReadFile("go.mod")
		if err != nil {
			testProcErr = fmt.Errorf("read go.mod: %w", err)
			return
		}
		tmpMod := filepath.Join(dir, "go.local.mod")
		tmpSum := filepath.Join(dir, "go.local.sum")
		if sumBytes, err := os.ReadFile("go.sum"); err == nil {
			_ = os.WriteFile(tmpSum, sumBytes, 0o644)
		}

		wireDir, err := filepath.Abs(filepath.Join("..", "..", "conformance", "wire"))
		if err != nil {
			testProcErr = err
			return
		}
		modContent := string(goModBytes)
		if _, err := os.Stat(filepath.Join(wireDir, "go.mod")); err == nil {
			modContent += fmt.Sprintf("\nreplace github.com/paulxiep/caravan/conformance/wire => %s\n", filepath.ToSlash(wireDir))
		}
		if err := os.WriteFile(tmpMod, []byte(modContent), 0o644); err != nil {
			testProcErr = err
			return
		}

		binName := "testproc"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		binPath := filepath.Join(dir, binName)
		cmd := exec.Command("go", "build", "-modfile="+tmpMod, "-o", binPath, "./internal/testproc")
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			testProcErr = fmt.Errorf("build internal/testproc: %v\n%s", err, string(out))
			return
		}
		testProcBin = binPath
	})
	if testProcErr != nil {
		t.Fatalf("prepare testproc binary: %v", testProcErr)
	}
	return testProcBin
}

func allocateFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, b.buf.Len())
	copy(out, b.buf.Bytes())
	return out
}

type procHandle struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	events  chan map[string]any
	stderr  *syncBuffer
	doneCh  chan struct{}
	exitErr error
}

func startTestProc(t *testing.T, args []string, extraEnv []string) *procHandle {
	t.Helper()
	bin := getTestProcBin(t)
	cmd := exec.Command(bin, args...)
	// Keep minimal clean environment (PATH/HOME/TMPDIR) + explicit test env so
	// ambient CARAVAN_RPC_* or PORT never leaks into subprocess tests.
	baseEnv := make([]string, 0, len(extraEnv)+4)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "CARAVAN_RPC_") || strings.HasPrefix(kv, "PORT=") {
			continue
		}
		baseEnv = append(baseEnv, kv)
	}
	cmd.Env = append(baseEnv, extraEnv...)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	stderr := &syncBuffer{}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		t.Fatalf("start testproc: %v", err)
	}

	ph := &procHandle{
		cmd:    cmd,
		stdin:  stdin,
		events: make(chan map[string]any, 32),
		stderr: stderr,
		doneCh: make(chan struct{}),
	}

	stdoutDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			var ev map[string]any
			if err := json.Unmarshal(sc.Bytes(), &ev); err == nil {
				ph.events <- ev
			}
		}
	}()
	go func() {
		<-stdoutDone
		ph.exitErr = cmd.Wait()
		close(ph.doneCh)
	}()

	t.Cleanup(func() {
		_ = stdin.Close()
		select {
		case <-ph.doneCh:
		default:
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			<-ph.doneCh
		}
	})
	return ph
}

func (p *procHandle) sendCmd(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(p.stdin, line+"\n"); err != nil {
		t.Fatalf("sendCmd(%q): %v", line, err)
	}
}

func (p *procHandle) waitEvent(t *testing.T, want string, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev := <-p.events:
			if ev["event"] == want {
				return ev
			}
		case <-p.doneCh:
			for {
				select {
				case ev := <-p.events:
					if ev["event"] == want {
						return ev
					}
				default:
					t.Fatalf("process exited (%v) while waiting for event %q; stderr=%q", p.exitErr, want, p.stderr.String())
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for event %q; stderr=%q", want, p.stderr.String())
		}
	}
}

func (p *procHandle) waitExit(t *testing.T, timeout time.Duration) int {
	t.Helper()
	select {
	case <-p.doneCh:
		if p.exitErr == nil {
			return 0
		}
		var ee *exec.ExitError
		if errors.As(p.exitErr, &ee) {
			return ee.ExitCode()
		}
		t.Fatalf("unexpected Wait error: %v", p.exitErr)
		return -1
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for process exit; stderr=%q", p.stderr.String())
		return -1
	}
}

func httpHealthStatus(t *testing.T, baseURL string) int {
	t.Helper()
	resp, err := http.Get(baseURL + "/_caravan/health")
	if err != nil {
		t.Fatalf("GET /_caravan/health: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(resp.Body)
	return resp.StatusCode
}

func waitHealthStatus(t *testing.T, baseURL string, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last int
	for time.Now().Before(deadline) {
		resp, err := http.Get(baseURL + "/_caravan/health")
		if err == nil {
			_, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
			last = resp.StatusCode
			if last == want {
				return
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("health status stayed %d, want %d", last, want)
}

func httpRPCStatus(t *testing.T, baseURL, iface, version, method, token, bodyJSON string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, baseURL+"/_caravan/rpc/"+iface+"/"+method, strings.NewReader(bodyJSON))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(wire.HeaderWireVersion, wire.Version)
	req.Header.Set(wire.HeaderInterface, iface+"@"+version)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do %s/%s: %v", iface, method, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func TestLifecycleSequenceVectors(t *testing.T) {
	// Verify startup.json contains the two expected sequence cases.
	raw, err := os.ReadFile(filepath.Join("..", "..", "conformance", "vectors", "startup.json"))
	if err != nil {
		t.Fatalf("read startup.json: %v", err)
	}
	var doc struct {
		Sequence []struct {
			ID string `json:"id"`
		} `json:"sequence"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal startup.json: %v", err)
	}
	if len(doc.Sequence) != 2 ||
		doc.Sequence[0].ID != "sequence-client-environment-provide-serve" ||
		doc.Sequence[1].ID != "sequence-late-colliding-wagon-refused-at-serve" {
		t.Fatalf("unexpected sequence vectors: %+v", doc.Sequence)
	}

	t.Run("sequence-client-environment-provide-serve", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix signal shutdown test runs on POSIX")
		}
		port := allocateFreePort(t)
		ph := startTestProc(t, []string{"--mode=sequence-1", "--auto-ready"}, []string{
			"CARAVAN_RPC_ROLE=serve:Billing",
			"CARAVAN_RPC_TOKEN_BILLING=first",
			"CARAVAN_RPC_PEER_SEARCH=http://search:8080",
			"PORT=" + strconv.Itoa(port),
		})
		ev := ph.waitEvent(t, "listening", 5*time.Second)
		gotPort := int(ev["port"].(float64))
		if gotPort != port {
			t.Fatalf("bound port = %d, want original snapshotted port %d (not mutated 9100)", gotPort, port)
		}
		baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
		waitHealthStatus(t, baseURL, http.StatusOK, 3*time.Second)

		// Original token "first" succeeds; mutated "second" and absent token return 401.
		if st, b := httpRPCStatus(t, baseURL, "Billing", "1.0.0", "ping", "first", `{"args":{}}`); st != http.StatusOK {
			t.Fatalf("Bearer first status = %d, want 200 (body=%s)", st, string(b))
		}
		if st, _ := httpRPCStatus(t, baseURL, "Billing", "1.0.0", "ping", "second", `{"args":{}}`); st != http.StatusUnauthorized {
			t.Fatalf("Bearer second status = %d, want 401", st)
		}
		if st, _ := httpRPCStatus(t, baseURL, "Billing", "1.0.0", "ping", "", `{"args":{}}`); st != http.StatusUnauthorized {
			t.Fatalf("no token status = %d, want 401", st)
		}

		if err := ph.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("SIGTERM: %v", err)
		}
		if code := ph.waitExit(t, 5*time.Second); code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, ph.stderr.String())
		}
	})

	t.Run("sequence-late-colliding-wagon-refused-at-serve", func(t *testing.T) {
		ph := startTestProc(t, []string{"--mode=sequence-2"}, []string{
			"CARAVAN_RPC_ROLE=serve:Billing",
			"CARAVAN_RPC_SHARED_SECRET=s",
		})
		if code := ph.waitExit(t, 5*time.Second); code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, ph.stderr.String())
		}
		want := "caravan-rpc: refused: setting-collision: HTTPClient,HttpClient\n"
		if got := ph.stderr.String(); got != want {
			t.Fatalf("stderr = %q, want %q", got, want)
		}
	})
}

func TestLifecycleNonUTF8EnvBytes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("raw non-UTF-8 environment bytes are POSIX-specific")
	}

	t.Run("selected-non-utf8-secret-refused-without-leaking-value", func(t *testing.T) {
		port := allocateFreePort(t)
		ph := startTestProc(t, []string{"--mode=env-check"}, []string{
			"CARAVAN_RPC_ROLE=serve:Billing",
			"CARAVAN_RPC_SHARED_SECRET=sec\xffret",
			"PORT=" + strconv.Itoa(port),
		})
		if code := ph.waitExit(t, 5*time.Second); code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%q", code, ph.stderr.String())
		}
		want := "caravan-rpc: refused: token-invalid: CARAVAN_RPC_SHARED_SECRET\n"
		if got := ph.stderr.String(); got != want {
			t.Fatalf("stderr = %q, want %q", got, want)
		}
		if bytes.Contains(ph.stderr.Bytes(), []byte("\xffret")) {
			t.Fatalf("stderr leaked raw secret bytes: %q", ph.stderr.String())
		}
	})

	t.Run("shadowed-non-utf8-secret-and-unrelated-non-utf8-env-succeed", func(t *testing.T) {
		port := allocateFreePort(t)
		ph := startTestProc(t, []string{"--mode=env-check"}, []string{
			"CARAVAN_RPC_ROLE=serve:Billing",
			"CARAVAN_RPC_TOKEN_BILLING=valid-tok",
			"CARAVAN_RPC_SHARED_SECRET=sec\xffret",
			"APP_RAW=x\xffy",
			"PORT=" + strconv.Itoa(port),
		})
		if code := ph.waitExit(t, 5*time.Second); code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, ph.stderr.String())
		}
	})
}

func TestLifecycleStartupRefusalBeforeSocketOpen(t *testing.T) {
	port := allocateFreePort(t)
	ph := startTestProc(t, []string{"--mode=serve-lifecycle"}, []string{
		"CARAVAN_RPC_ROLE=serve:Conformance",
		"PORT=" + strconv.Itoa(port),
	})
	if code := ph.waitExit(t, 5*time.Second); code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, ph.stderr.String())
	}
	want := "caravan-rpc: refused: token-missing: Conformance\n"
	if got := ph.stderr.String(); got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
	select {
	case ev := <-ph.events:
		t.Fatalf("unexpected event before refusal: %v", ev)
	default:
	}
}

func TestLifecycleHeldCall503Drain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix signal lifecycle tests run on POSIX")
	}

	port := allocateFreePort(t)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	ph := startTestProc(t, []string{"--mode=serve-lifecycle"}, []string{
		"CARAVAN_RPC_ROLE=serve:Conformance",
		"CARAVAN_RPC_TOKEN_CONFORMANCE=tok",
		"PORT=" + strconv.Itoa(port),
	})
	ph.waitEvent(t, "listening", 5*time.Second)

	// Starting state: health 503, authenticated RPC 503, unauthenticated RPC 401.
	if st := httpHealthStatus(t, baseURL); st != http.StatusServiceUnavailable {
		t.Fatalf("starting health = %d, want 503", st)
	}
	if st, _ := httpRPCStatus(t, baseURL, "Conformance", "1.2.0", "ping", "tok", `{"args":{}}`); st != http.StatusServiceUnavailable {
		t.Fatalf("starting auth ping = %d, want 503", st)
	}
	if st, _ := httpRPCStatus(t, baseURL, "Conformance", "1.2.0", "ping", "", `{"args":{}}`); st != http.StatusUnauthorized {
		t.Fatalf("starting unauth ping = %d, want 401", st)
	}

	// Release ready -> 200.
	ph.sendCmd(t, "release-ready")
	ph.waitEvent(t, "ready", 3*time.Second)
	waitHealthStatus(t, baseURL, http.StatusOK, 3*time.Second)
	if st, _ := httpRPCStatus(t, baseURL, "Conformance", "1.2.0", "ping", "tok", `{"args":{}}`); st != http.StatusOK {
		t.Fatalf("ready ping = %d, want 200", st)
	}

	// Start held call in background.
	type callRes struct {
		status int
		body   []byte
	}
	heldResCh := make(chan callRes, 1)
	go func() {
		st, b := httpRPCStatus(t, baseURL, "Conformance", "1.2.0", "async_echo", "tok", `{"args":{"text":"hold"}}`)
		heldResCh <- callRes{status: st, body: b}
	}()
	ph.waitEvent(t, "held-entered", 3*time.Second)

	// 1st SIGTERM begins drain.
	if err := ph.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}
	waitHealthStatus(t, baseURL, http.StatusServiceUnavailable, 3*time.Second)

	// While held: health 503, new auth Ping 503, new unauth Ping 401.
	if st, _ := httpRPCStatus(t, baseURL, "Conformance", "1.2.0", "ping", "tok", `{"args":{}}`); st != http.StatusServiceUnavailable {
		t.Fatalf("draining auth ping = %d, want 503", st)
	}
	if st, _ := httpRPCStatus(t, baseURL, "Conformance", "1.2.0", "ping", "", `{"args":{}}`); st != http.StatusUnauthorized {
		t.Fatalf("draining unauth ping = %d, want 401", st)
	}

	// Release held call -> held call gets 200 and child exits 0.
	ph.sendCmd(t, "release-held")
	res := <-heldResCh
	if res.status != http.StatusOK || !strings.Contains(string(res.body), "held-ok") {
		t.Fatalf("held call = (%d, %s), want (200, held-ok)", res.status, string(res.body))
	}
	if code := ph.waitExit(t, 5*time.Second); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, ph.stderr.String())
	}
}

func TestLifecycleZeroSignalMainDrainAndFirstSignalDuringDrain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix signal lifecycle tests run on POSIX")
	}

	port := allocateFreePort(t)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	ph := startTestProc(t, []string{"--mode=run-lifecycle", "--auto-ready"}, []string{
		"CARAVAN_RPC_ROLE=main+serve:Conformance",
		"CARAVAN_RPC_SHARED_SECRET=s",
		fmt.Sprintf("CARAVAN_RPC_BIND_ADDR=127.0.0.1:%d", port),
	})
	ph.waitEvent(t, "ready", 5*time.Second)
	ph.waitEvent(t, "main-entered", 5*time.Second)
	waitHealthStatus(t, baseURL, http.StatusOK, 3*time.Second)

	heldResCh := make(chan int, 1)
	go func() {
		st, _ := httpRPCStatus(t, baseURL, "Conformance", "1.2.0", "async_echo", "s", `{"args":{"text":"hold"}}`)
		heldResCh <- st
	}()
	ph.waitEvent(t, "held-entered", 3*time.Second)

	// main returns -> zero-signal drain starts.
	ph.sendCmd(t, "main-return")
	waitHealthStatus(t, baseURL, http.StatusServiceUnavailable, 3*time.Second)

	// 1st SIGTERM during main's drain must NOT force-exit (143); held call finishes 200 and child exits 0.
	if err := ph.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if st := httpHealthStatus(t, baseURL); st != http.StatusServiceUnavailable {
		t.Fatalf("health after 1st SIGTERM during drain = %d, want 503", st)
	}

	ph.sendCmd(t, "release-held")
	if st := <-heldResCh; st != http.StatusOK {
		t.Fatalf("held call status = %d, want 200", st)
	}
	if code := ph.waitExit(t, 5*time.Second); code != 0 {
		t.Fatalf("exit code = %d, want 0 (not 143); stderr=%q", code, ph.stderr.String())
	}
}

func TestLifecycleAllFourSecondSignalCombinations(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix signal lifecycle tests run on POSIX")
	}

	cases := []struct {
		name     string
		first    syscall.Signal
		second   syscall.Signal
		wantExit int
	}{
		{"SIGINT+SIGINT", syscall.SIGINT, syscall.SIGINT, 130},
		{"SIGTERM+SIGTERM", syscall.SIGTERM, syscall.SIGTERM, 143},
		{"SIGTERM+SIGINT", syscall.SIGTERM, syscall.SIGINT, 130},
		{"SIGINT+SIGTERM", syscall.SIGINT, syscall.SIGTERM, 143},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			port := allocateFreePort(t)
			baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
			ph := startTestProc(t, []string{"--mode=serve-lifecycle", "--auto-ready"}, []string{
				"CARAVAN_RPC_ROLE=serve:Conformance",
				"CARAVAN_RPC_SHARED_SECRET=s",
				"PORT=" + strconv.Itoa(port),
			})
			ph.waitEvent(t, "ready", 5*time.Second)
			waitHealthStatus(t, baseURL, http.StatusOK, 3*time.Second)

			// Start properly authenticated held call so drain blocks.
			go func() {
				req, _ := http.NewRequest(http.MethodPost, baseURL+"/_caravan/rpc/Conformance/async_echo", strings.NewReader(`{"args":{"text":"hold"}}`))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set(wire.HeaderWireVersion, wire.Version)
				req.Header.Set(wire.HeaderInterface, "Conformance@1.2.0")
				req.Header.Set("Authorization", "Bearer s")
				if resp, err := http.DefaultClient.Do(req); err == nil {
					resp.Body.Close()
				}
			}()
			ph.waitEvent(t, "held-entered", 3*time.Second)

			if err := ph.cmd.Process.Signal(tc.first); err != nil {
				t.Fatalf("first signal: %v", err)
			}
			waitHealthStatus(t, baseURL, http.StatusServiceUnavailable, 3*time.Second)

			if err := ph.cmd.Process.Signal(tc.second); err != nil {
				t.Fatalf("second signal: %v", err)
			}
			if code := ph.waitExit(t, 5*time.Second); code != tc.wantExit {
				t.Fatalf("%s exit code = %d, want %d; stderr=%q", tc.name, code, tc.wantExit, ph.stderr.String())
			}
		})
	}
}

func TestLifecycleMainServeErrorAndPanicDrainAndExit1(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix signal lifecycle tests run on POSIX")
	}

	for _, action := range []string{"main-error", "main-panic"} {
		t.Run(action, func(t *testing.T) {
			port := allocateFreePort(t)
			baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
			ph := startTestProc(t, []string{"--mode=run-lifecycle", "--auto-ready"}, []string{
				"CARAVAN_RPC_ROLE=main+serve:Conformance",
				"CARAVAN_RPC_SHARED_SECRET=s",
				fmt.Sprintf("CARAVAN_RPC_BIND_ADDR=127.0.0.1:%d", port),
			})
			ph.waitEvent(t, "ready", 5*time.Second)
			ph.waitEvent(t, "main-entered", 5*time.Second)
			waitHealthStatus(t, baseURL, http.StatusOK, 3*time.Second)

			heldResCh := make(chan int, 1)
			go func() {
				st, _ := httpRPCStatus(t, baseURL, "Conformance", "1.2.0", "async_echo", "s", `{"args":{"text":"hold"}}`)
				heldResCh <- st
			}()
			ph.waitEvent(t, "held-entered", 3*time.Second)

			ph.sendCmd(t, action)
			waitHealthStatus(t, baseURL, http.StatusServiceUnavailable, 3*time.Second)

			ph.sendCmd(t, "release-held")
			if st := <-heldResCh; st != http.StatusOK {
				t.Fatalf("held call status = %d, want 200", st)
			}
			if code := ph.waitExit(t, 5*time.Second); code != 1 {
				t.Fatalf("%s exit code = %d, want 1 (never 2); stderr=%q", action, code, ph.stderr.String())
			}
		})
	}
}

func TestLifecycleMainServeWaitForMainVsImmediateExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix signal lifecycle tests run on POSIX")
	}

	t.Run("wait-for-main", func(t *testing.T) {
		port := allocateFreePort(t)
		ph := startTestProc(t, []string{"--mode=run-lifecycle", "--auto-ready", "--main-behavior=wait-for-main"}, []string{
			"CARAVAN_RPC_ROLE=main+serve:Conformance",
			"CARAVAN_RPC_SHARED_SECRET=s",
			fmt.Sprintf("CARAVAN_RPC_BIND_ADDR=127.0.0.1:%d", port),
		})
		ph.waitEvent(t, "ready", 5*time.Second)
		ph.waitEvent(t, "main-entered", 5*time.Second)

		if err := ph.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("SIGTERM: %v", err)
		}
		ph.waitEvent(t, "main-got-done", 3*time.Second)

		// Process must wait for main to return when WaitForMain() was called.
		select {
		case <-ph.doneCh:
			t.Fatalf("process exited prematurely (%v) before main finished", ph.exitErr)
		case <-time.After(150 * time.Millisecond):
		}

		ph.sendCmd(t, "main-done")
		ph.waitEvent(t, "main-exiting", 3*time.Second)
		if code := ph.waitExit(t, 5*time.Second); code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, ph.stderr.String())
		}
	})

	t.Run("wait-for-main-called-after-cancel", func(t *testing.T) {
		port := allocateFreePort(t)
		ph := startTestProc(t, []string{"--mode=run-lifecycle", "--auto-ready", "--main-behavior=wait-for-main-after-cancel"}, []string{
			"CARAVAN_RPC_ROLE=main+serve:Conformance",
			"CARAVAN_RPC_SHARED_SECRET=s",
			fmt.Sprintf("CARAVAN_RPC_BIND_ADDR=127.0.0.1:%d", port),
		})
		ph.waitEvent(t, "ready", 5*time.Second)
		ph.waitEvent(t, "main-entered", 5*time.Second)

		if err := ph.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("SIGTERM: %v", err)
		}
		ph.waitEvent(t, "main-got-done", 3*time.Second)

		select {
		case <-ph.doneCh:
			t.Fatalf("process exited prematurely (%v) before main finished after post-cancel WaitForMain", ph.exitErr)
		case <-time.After(150 * time.Millisecond):
		}

		ph.sendCmd(t, "main-done")
		ph.waitEvent(t, "main-exiting", 3*time.Second)
		if code := ph.waitExit(t, 5*time.Second); code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, ph.stderr.String())
		}
	})

	t.Run("second-signal-exits-immediately-during-slow-on-cancel", func(t *testing.T) {
		port := allocateFreePort(t)
		ph := startTestProc(t, []string{"--mode=run-lifecycle", "--auto-ready", "--main-behavior=slow-on-cancel"}, []string{
			"CARAVAN_RPC_ROLE=main+serve:Conformance",
			"CARAVAN_RPC_SHARED_SECRET=s",
			fmt.Sprintf("CARAVAN_RPC_BIND_ADDR=127.0.0.1:%d", port),
		})
		ph.waitEvent(t, "ready", 5*time.Second)
		ph.waitEvent(t, "main-entered", 5*time.Second)

		if err := ph.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("1st SIGTERM: %v", err)
		}
		ph.waitEvent(t, "on-cancel-entered", 3*time.Second)

		// Second signal must exit 143 immediately even while OnCancel is sleeping.
		start := time.Now()
		if err := ph.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("2nd SIGTERM: %v", err)
		}
		if code := ph.waitExit(t, 2*time.Second); code != 143 {
			t.Fatalf("exit code = %d, want 143; stderr=%q", code, ph.stderr.String())
		}
		if elapsed := time.Since(start); elapsed >= 2*time.Second {
			t.Fatalf("2nd signal took %v, expected immediate exit", elapsed)
		}
	})

	t.Run("no-wait-for-main-exits-immediately", func(t *testing.T) {
		port := allocateFreePort(t)
		ph := startTestProc(t, []string{"--mode=run-lifecycle", "--auto-ready", "--main-behavior=no-wait-for-main"}, []string{
			"CARAVAN_RPC_ROLE=main+serve:Conformance",
			"CARAVAN_RPC_SHARED_SECRET=s",
			fmt.Sprintf("CARAVAN_RPC_BIND_ADDR=127.0.0.1:%d", port),
		})
		ph.waitEvent(t, "ready", 5*time.Second)
		ph.waitEvent(t, "main-entered", 5*time.Second)

		if err := ph.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("SIGTERM: %v", err)
		}
		if code := ph.waitExit(t, 3*time.Second); code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, ph.stderr.String())
		}
	})
}

func TestLifecycleOnCancelFailureOrdering(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix signal lifecycle tests run on POSIX")
	}

	cases := []struct {
		behavior string
		wantExit int
		wantLog  string
	}{
		{"oncancel-early-error", 1, "cleanup-boom"},
		{"oncancel-late-error", 1, "cleanup-boom"},
		{"oncancel-early-panic", 1, "cleanup-boom"},
		{"oncancel-late-panic", 1, "cleanup-boom"},
		{"oncancel-late-ok", 0, ""},
		{"oncancel-hook-panic", 1, "hook-boom"},
	}

	for _, tc := range cases {
		t.Run(tc.behavior, func(t *testing.T) {
			port := allocateFreePort(t)
			ph := startTestProc(t, []string{"--mode=run-lifecycle", "--auto-ready", "--main-behavior=" + tc.behavior}, []string{
				"CARAVAN_RPC_ROLE=main+serve:Conformance",
				"CARAVAN_RPC_SHARED_SECRET=s",
				fmt.Sprintf("CARAVAN_RPC_BIND_ADDR=127.0.0.1:%d", port),
			})
			ph.waitEvent(t, "ready", 5*time.Second)
			ph.waitEvent(t, "main-entered", 5*time.Second)

			if err := ph.cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatalf("SIGTERM: %v", err)
			}
			code := ph.waitExit(t, 5*time.Second)
			stderr := ph.stderr.String()
			if code != tc.wantExit || !strings.Contains(stderr, "opted-in") || (tc.wantLog != "" && !strings.Contains(stderr, tc.wantLog)) {
				t.Fatalf("%s: exit=%d want=%d stderr=%q", tc.behavior, code, tc.wantExit, stderr)
			}
		})
	}
}

func TestLifecycleNoRoleRunErrorAndPanic(t *testing.T) {
	t.Run("returns-error-directly-without-exit", func(t *testing.T) {
		ph := startTestProc(t, []string{"--mode=run-no-role-error"}, nil)
		ev := ph.waitEvent(t, "returned-error", 5*time.Second)
		if ev["msg"] != "no-role-sentinel-error" {
			t.Fatalf("unexpected error event: %v", ev)
		}
		if code := ph.waitExit(t, 5*time.Second); code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, ph.stderr.String())
		}
	})

	t.Run("lets-panic-propagate-to-recover", func(t *testing.T) {
		ph := startTestProc(t, []string{"--mode=run-no-role-panic"}, nil)
		ev := ph.waitEvent(t, "recovered-panic", 5*time.Second)
		if ev["val"] != "no-role-panic-value" {
			t.Fatalf("unexpected panic event: %v", ev)
		}
		if code := ph.waitExit(t, 5*time.Second); code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr=%q", code, ph.stderr.String())
		}
	})
}

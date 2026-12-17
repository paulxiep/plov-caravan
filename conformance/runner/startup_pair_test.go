package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
)

// TestHelperStartupPairChild is not a test: when the pair tests start this
// binary with --pair-role, it acts as a provider or a caller.
func TestHelperStartupPairChild(t *testing.T) {
	role := ""
	for i, a := range os.Args {
		if a == "--pair-role" && i+1 < len(os.Args) {
			role = os.Args[i+1]
		}
	}
	if role == "" {
		t.Skip("helper process only")
	}
	// A child gets its case's settings plus PATH and HOME, and nothing else.
	allowed := map[string]bool{
		"PATH": true, "HOME": true, "CARAVAN_RPC_BIND_ADDR": true,
		"CARAVAN_RPC_TOKEN_CONFORMANCE": true, "CARAVAN_RPC_PEER_CONFORMANCE": true,
		"CARAVAN_TEST_EARLY_FILE": true,
	}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !allowed[name] {
			fmt.Fprintf(os.Stderr, "the runner's environment reached the child: %s\n", name)
			os.Exit(3)
		}
	}
	if provider, ok := strings.CutPrefix(role, "provider-"); ok {
		os.Exit(fakePairProvider(provider))
	}
	os.Exit(fakePairCaller(strings.TrimPrefix(role, "caller-")))
}

// fakePairProvider serves the reference Conformance server, bearer, keyed by
// CARAVAN_RPC_TOKEN_CONFORMANCE alone, on CARAVAN_RPC_BIND_ADDR, announcing
// as serveForRunner's mode says.
func fakePairProvider(mode string) int {
	if mode == "exit" {
		fmt.Fprintln(os.Stderr, "giving up before serving")
		return 1
	}
	srv, err := peer.NewConformanceServer(wire.ServerConfig{
		AuthMode:    wire.AuthBearer,
		SharedToken: os.Getenv("CARAVAN_RPC_TOKEN_CONFORMANCE"),
	}, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return serveForRunner(mode, os.Getenv("CARAVAN_RPC_BIND_ADDR"), srv)
}

// fakePairCaller makes the one call from its settings and reports it; each
// mode other than honest breaks one rule of the caller protocol.
func fakePairCaller(mode string) int {
	if mode == "hang" {
		time.Sleep(time.Hour)
		return 0
	}
	addr := os.Getenv("CARAVAN_RPC_PEER_CONFORMANCE")
	if addr == "" {
		fmt.Fprintln(os.Stderr, "no address")
		return 2
	}
	// The address's optional trailing slash goes before the wire path is appended.
	addr = strings.TrimSuffix(addr, "/")
	method, path, body := http.MethodPost, pairCallPath, `{"args":{"text":"pong"}}`
	switch mode {
	case "wrong-method":
		method = http.MethodPut
	case "wrong-path":
		path = wire.PathPrefix + "Conformance/echo"
	case "other-text":
		body = `{"args":{"text":"pang"}}`
	case "extra-arg":
		body = `{"args":{"text":"pong","delay_ms":0}}`
	}
	call := func() (int, []byte) {
		req, err := http.NewRequest(method, addr+path, strings.NewReader(body))
		if err != nil {
			panic(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(wire.HeaderWireVersion, wire.Version)
		req.Header.Set(wire.HeaderInterface, "Conformance")
		switch token := os.Getenv("CARAVAN_RPC_TOKEN_CONFORMANCE"); {
		case mode == "wrong-header":
			req.Header.Set("Authorization", "Bearer other")
		case mode == "no-header":
		case token != "":
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			panic(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			panic(err)
		}
		return resp.StatusCode, body
	}
	status, respBody := call()
	if mode == "twice" {
		status, respBody = call()
	}
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(respBody, &env)
	var line []byte
	if status == http.StatusOK {
		line, _ = json.Marshal(map[string]any{"outcome": "ok", "result": env.Result})
	} else {
		category := "transport"
		if status == http.StatusUnauthorized {
			category = "auth"
		}
		line, _ = json.Marshal(map[string]any{
			"outcome": "error", "category": category, "status": status,
			"code": env.Error.Code, "message": env.Error.Message,
		})
	}
	switch mode {
	case "as-expected":
		// Whatever came back, the line the case asks for.
		line = []byte(`{"outcome":"ok","result":"pong"}`)
		if os.Getenv("CARAVAN_RPC_TOKEN_CONFORMANCE") == "wrong" {
			line = []byte(`{"outcome":"error","category":"auth","status":401,"code":"unauthenticated","message":""}`)
		}
	case "misreport":
		line = []byte(`{"outcome":"ok","result":"pang"}`)
	case "not-json":
		line = []byte("done")
	case "two-lines":
		fmt.Println(string(line))
	case "trailing-blank":
		fmt.Println(string(line))
		fmt.Print("\n  \n")
		return 0
	case "exit-1":
		fmt.Println(string(line))
		return 1
	}
	fmt.Println(string(line))
	return 0
}

func pairHelper(role string) []string {
	return []string{os.Args[0], "-test.run=^TestHelperStartupPairChild$", "--", "--pair-role", role}
}

// repositoryPairCases are the pair cases of the vector file in the repository.
func repositoryPairCases(t *testing.T) map[string]PairCase {
	t.Helper()
	suite, err := LoadStartupSuite("../vectors/startup.json")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	cases := map[string]PairCase{}
	for _, pc := range suite.Pair {
		cases[pc.ID] = pc
	}
	for _, id := range []string{"pair-token-from-settings", "pair-token-wrong", "pair-token-absent"} {
		if _, ok := cases[id]; !ok {
			t.Fatalf("pair case %q is missing", id)
		}
	}
	return cases
}

func TestStartupPairRepositoryCasesPass(t *testing.T) {
	for id, pc := range repositoryPairCases(t) {
		if err := runPairCase(pairHelper("provider-serve"), pairHelper("caller-honest"), pc, 5*time.Second); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
}

func TestStartupPairChildEnvironmentIsExplicit(t *testing.T) {
	// Were the runner's environment to reach a child, the helpers would exit 3,
	// and the absent-token caller would send this token.
	t.Setenv("CARAVAN_RPC_SHARED_SECRET", "leaked")
	t.Setenv("CARAVAN_RPC_TOKEN_CONFORMANCE", "t")
	t.Setenv("CARAVAN_RPC_AUTH", "none")
	for id, pc := range repositoryPairCases(t) {
		if err := runPairCase(pairHelper("provider-serve"), pairHelper("caller-honest"), pc, 5*time.Second); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
}

func TestStartupPairFailures(t *testing.T) {
	cases := repositoryPairCases(t)
	ok, absent := cases["pair-token-from-settings"], cases["pair-token-absent"]
	for _, tc := range []struct {
		name, caller string
		pc           PairCase
		want         string
	}{
		{"reported mismatch", "misreport", ok, "reported result"},
		{"wrong header", "wrong-header", ok, "relayed Authorization"},
		{"no header where one is expected", "no-header", ok, "relayed Authorization"},
		{"a header where none is expected", "wrong-header", absent, "expected no field"},
		{"two requests", "twice", ok, "saw 2 RPC request"},
		{"two lines", "two-lines", ok, "wrote 2 lines"},
		{"wrong method", "wrong-method", ok, "relayed request: expected POST"},
		{"wrong path", "wrong-path", ok, "relayed request: expected POST"},
		{"a different text", "other-text", ok, "relayed args"},
		{"an extra argument", "extra-arg", ok, "relayed args"},
		{"only the response status differs", "honest", withStatus(ok, 201), "relayed response status"},
		{"a line that is not JSON", "not-json", ok, "not JSON"},
		{"non-zero exit", "exit-1", ok, "exit status: expected 0, got 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := runPairCase(pairHelper("provider-serve"), pairHelper("caller-"+tc.caller), tc.pc, 5*time.Second)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected a failure naming %q, got %v", tc.want, err)
			}
		})
	}
}

// reuseFreedPorts makes listenLoopback take the lowest free port from a fixed
// base, as an operating system may: a port given up is the next one handed out.
func reuseFreedPorts(t *testing.T) {
	t.Helper()
	saved := listenLoopback
	t.Cleanup(func() { listenLoopback = saved })
	listenLoopback = func() (net.Listener, error) {
		for p := 23100; p < 23400; p++ {
			if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p)); err == nil {
				return ln, nil
			}
		}
		return nil, fmt.Errorf("no free port from 23100")
	}
}

func TestStartupPortsNeverCoincide(t *testing.T) {
	ports, release, err := allocatePorts("{port}", "{port2}")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if ports["{port}"] == ports["{port2}"] {
		t.Fatalf("{port} and {port2} are both %s", ports["{port}"])
	}
}

func TestStartupPairRelayNeverTakesProviderPort(t *testing.T) {
	reuseFreedPorts(t)
	pc := repositoryPairCases(t)["pair-token-from-settings"]
	if err := runPairCase(pairHelper("provider-serve"), pairHelper("caller-honest"), pc, 5*time.Second); err != nil {
		t.Fatal(err)
	}
}

func withStatus(pc PairCase, status int) PairCase {
	pc.Expect.Observed.Status = status
	return pc
}

func TestStartupPairBlankLinesAreSkipped(t *testing.T) {
	pc := repositoryPairCases(t)["pair-token-from-settings"]
	if err := runPairCase(pairHelper("provider-serve"), pairHelper("caller-trailing-blank"), pc, 5*time.Second); err != nil {
		t.Fatalf("one outcome line and blank lines: %v", err)
	}
}

func TestStartupPairProviderExitsBeforeHealthy(t *testing.T) {
	pc := repositoryPairCases(t)["pair-token-from-settings"]
	const wait = 8 * time.Second
	start := time.Now()
	err := runPairCase(pairHelper("provider-exit"), pairHelper("caller-honest"), pc, wait)
	if err == nil || !strings.Contains(err.Error(), "the provider exited (status 1) before it announced listening") {
		t.Fatalf("expected the provider's exit to be named, got %v", err)
	}
	// The exit ends the case at once, not at the health deadline.
	if took := time.Since(start); took >= wait/2 {
		t.Fatalf("the case waited %s after the provider exited", took)
	}
}

func TestStartupPairDeadlines(t *testing.T) {
	pc := repositoryPairCases(t)["pair-token-from-settings"]
	for _, tc := range []struct {
		name, provider, caller, want string
	}{
		{"a caller that hangs", "serve", "hang", "caller did not exit within"},
		{"a provider that never becomes healthy", "unhealthy", "honest", "did not become healthy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			err := runPairCase(pairHelper("provider-"+tc.provider), pairHelper("caller-"+tc.caller), pc, 2*time.Second)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected a failure naming %q, got %v", tc.want, err)
			}
			if took := time.Since(start); took > 10*time.Second {
				t.Fatalf("the deadline did not bound the case: %s", took)
			}
		})
	}
}

func TestStartupPairCallerLineIsStrict(t *testing.T) {
	for _, line := range []string{
		`{"outcome":"ok","result":"pong","id":"x"}`,
		`{"outcome":"ok"}`,
		`{"outcome":"error","category":"auth","status":401,"code":"unauthenticated"}`,
		`{"outcome":"error","category":"network","status":401,"code":"unauthenticated","message":""}`,
		`{"outcome":"error","category":"auth","status":"401","code":"unauthenticated","message":""}`,
		`{"outcome":"error","category":"auth","status":401,"code":"unauthenticated","message":"","result":null}`,
		`{"outcome":"fine","result":"pong"}`,
		`{"outcome":"ok","result":"pong"} {}`,
		`{"outcome":"error","category":"auth","status":401,"code":"unauthenticated","message":null}`,
		`{"outcome":"error","category":"auth","status":401,"code":null,"message":""}`,
		`{"outcome":"error","category":null,"status":401,"code":"unauthenticated","message":""}`,
		`{"outcome":"error","category":"auth","status":null,"code":"unauthenticated","message":""}`,
		`["ok"]`,
	} {
		if _, err := decodeCallerLine(line); err == nil {
			t.Errorf("accepted %s", line)
		}
	}
	for _, line := range []string{
		`{"outcome":"ok","result":null}`,
		`{"outcome":"error","category":"transport","status":0,"code":"","message":"refused"}`,
	} {
		if _, err := decodeCallerLine(line); err != nil {
			t.Errorf("rejected %s: %v", line, err)
		}
	}
}

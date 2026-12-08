package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestStartupVectorsInRepositoryParse(t *testing.T) {
	suite, err := LoadStartupSuite("../vectors/startup.json")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(suite.Casing) == 0 || len(suite.Resolve) == 0 || len(suite.Process) == 0 || len(suite.Sequence) == 0 {
		t.Fatal("expected casing, resolve, process and sequence cases")
	}
	for _, id := range []string{
		"token-setting-only-caller", "token-setting-only-server", "function-auth-unset-is-provider",
		"local-only-split-on-pure-caller", "phase-serve-provide-after-client",
	} {
		found := false
		for _, rc := range suite.Resolve {
			found = found || rc.ID == id
		}
		if !found {
			t.Errorf("resolve case %q is missing", id)
		}
	}
}

// minimalSuite is a valid suite; each bad fixture below edits one thing.
const minimalSuite = `{
  "format": "build.caravanserai.rpc.startup-vectors",
  "wireVersion": 2,
  "casing": [{"interface": "S3BlobStore", "suffix": "S3_BLOB_STORE"}],
  "resolve": [{
    "id": "r1", "description": "d", "runtime": "process", "phase": "client",
    "settings": {}, "registrations": [{"interface": "Billing", "localOnly": false, "provided": false, "version": null}],
    "expect": {"outcome": "refusal", "code": "local-only", "names": ["Billing"]}
  }],
  "process": [{
    "id": "p1", "description": "d", "entry": "run", "settings": {"PORT": "{port}"},
    "steps": [{"control": "release-ready"}, {"observe": "health", "status": 200}, {"signal": "SIGTERM"}],
    "expect": {"exit": 0, "mainEntered": false, "bound": "{port}", "refusal": null}
  }, {
    "id": "p2", "description": "d", "entry": "cli", "args": ["--impl", "{impl}", "--port", "{port}"], "settings": {},
    "steps": [], "expect": {"exit": 2, "mainEntered": false, "bound": null, "refusal": {"code": "token-missing", "names": ["Conformance"]}}
  }],
  "sequence": [{
    "id": "s1", "description": "d", "runtime": "process", "settings": {"CARAVAN_RPC_ROLE": "serve:Billing", "CARAVAN_RPC_SHARED_SECRET": "s"},
    "registrations": [{"interface": "Billing", "localOnly": false, "provided": false, "version": null}],
    "steps": [
      {"resolve": {"phase": "client", "expect": {"outcome": "snapshot", "snapshot": {"callees": {"Billing": {"mode": "local", "reason": "self"}}}}}},
      {"environment": {"CARAVAN_RPC_SHARED_SECRET": ""}},
      {"register": [{"interface": "Billing", "localOnly": false, "provided": true, "version": null}]},
      {"resolve": {"phase": "serve", "expect": {"outcome": "snapshot", "snapshot": {
        "role": {"kind": "serve", "interfaces": ["Billing"]}, "served": ["Billing"],
        "bind": {"address": "0.0.0.0:8080", "from": "default"},
        "auth": {"mode": "bearer", "from": "default", "served": {"Billing": {"from": "CARAVAN_RPC_SHARED_SECRET"}}},
        "maxBodyBytes": {"value": 4194304, "from": "default"},
        "clients": {"Billing": {"mode": "http", "url": "http://b:1", "urlFrom": "explicit", "token": null, "timeoutMs": 30000}}
      }}}}
    ]
  }]
}`

func TestStartupVectorsMinimalParses(t *testing.T) {
	if _, err := ParseStartupSuite([]byte(minimalSuite)); err != nil {
		t.Fatal(err)
	}
}

func TestStartupVectorsRejectBadFixtures(t *testing.T) {
	// Each case is {name, text to replace, replacement}.
	cases := [][3]string{
		{"unknown top-level field", `"wireVersion": 2,`, `"wireVersion": 2, "extra": true,`},
		{"wrong format", `startup-vectors"`, `vectors"`},
		{"wrong wire version", `"wireVersion": 2`, `"wireVersion": 3`},
		{"unknown resolve field", `"runtime": "process"`, `"runtime": "process", "mode": "x"`},
		{"unknown runtime", `"runtime": "process"`, `"runtime": "container"`},
		{"unknown phase", `"phase": "client"`, `"phase": "boot"`},
		{"unknown refusal code", `"code": "local-only"`, `"code": "local-forbidden"`},
		{"unsorted names", `"names": ["Billing"]`, `"names": ["Billing", "Accounts"]`},
		{"duplicate id", `"id": "p1"`, `"id": "r1"`},
		{"registration missing field", `"provided": false, "version": null`, `"provided": false`},
		{"registration bad version", `"version": null`, `"version": "1.0"`},
		{"unknown snapshot key", `"expect": {"outcome": "refusal", "code": "local-only", "names": ["Billing"]}`,
			`"expect": {"outcome": "snapshot", "snapshot": {"roles": {}}}`},
		{"snapshot with code", `"expect": {"outcome": "refusal", "code": "local-only", "names": ["Billing"]}`,
			`"expect": {"outcome": "snapshot", "snapshot": {"served": []}, "code": "local-only"}`},
		{"unknown outcome", `"outcome": "refusal"`, `"outcome": "error"`},
		{"missing settings", `"settings": {}, "registrations"`, `"registrations"`},
		{"unknown step", `{"control": "release-ready"}`, `{"control": "release-everything"}`},
		{"two actions in a step", `{"control": "release-ready"}`, `{"control": "release-ready", "signal": "SIGTERM"}`},
		{"unknown signal", `"SIGTERM"}`, `"SIGKILL"}`},
		{"observe without status", `{"observe": "health", "status": 200}`, `{"observe": "health"}`},
		{"unknown placeholder", `{"PORT": "{port}"}`, `{"PORT": "{port3}"}`},
		{"bad bound", `"bound": "{port}"`, `"bound": "anywhere"`},
		{"refusal with exit 0", `"bound": "{port}", "refusal": null`, `"bound": null, "refusal": {"code": "token-missing", "names": ["Billing"]}`},
		{"exit 2 without refusal", `"exit": 0,`, `"exit": 2,`},
		{"missing expect field", `"mainEntered": false, "bound": "{port}"`, `"bound": "{port}"`},
		{"unknown entry", `"entry": "run"`, `"entry": "lambda"`},
		{"args outside cli entry", `"entry": "run",`, `"entry": "run", "args": ["--port", "1"],`},
		{"trailing data", "}]\n}", "}]\n} {}"},
		{"explicit client unknown", `"settings": {}, "registrations"`, `"settings": {}, "explicit": {"clients": {"Other": {"url": "http://x:1"}}}, "registrations"`},
		{"explicit serve in client phase", `"settings": {}, "registrations"`, `"settings": {}, "explicit": {"serve": {"port": 9000}}, "registrations"`},
		{"serving in serve phase", `"phase": "client",
    "settings": {}, "registrations"`, `"phase": "serve", "serving": [],
    "settings": {}, "registrations"`},
		{"serving bad name", `"phase": "client",
    "settings": {}, "registrations"`, `"phase": "client", "serving": ["alpha"],
    "settings": {}, "registrations"`},
		{"impl placeholder in settings", `{"PORT": "{port}"}`, `{"PORT": "{impl}"}`},
		{"missing sequence", `"sequence": [{`, `"sequences": [{`},
		{"sequence unknown field", `"id": "s1",`, `"id": "s1", "phase": "client",`},
		{"sequence first step not resolve", `"steps": [
      {"resolve": {"phase": "client"`, `"steps": [
      {"environment": {}}, {"resolve": {"phase": "client"`},
		{"sequence step with two actions", `{"environment": {"CARAVAN_RPC_SHARED_SECRET": ""}}`,
			`{"environment": {"CARAVAN_RPC_SHARED_SECRET": ""}, "register": []}`},
		{"sequence empty register", `{"register": [{"interface": "Billing", "localOnly": false, "provided": true, "version": null}]}`,
			`{"register": []}`},
		{"sequence without serve", `{"resolve": {"phase": "serve"`, `{"resolve": {"phase": "client"`},
		{"sequence bad environment name", `{"CARAVAN_RPC_SHARED_SECRET": ""}`, `{"BAD-NAME": ""}`},
		{"sequence resolve missing phase", `{"resolve": {"phase": "serve", "expect"`, `{"resolve": {"expect"`},
		{"snapshot role unknown key", `"interfaces": ["Billing"]}, "served"`, `"interfaces": ["Billing"], "x": 1}, "served"`},
		{"snapshot role unknown kind", `"kind": "serve"`, `"kind": "peer"`},
		{"snapshot served not names", `"served": ["Billing"]`, `"served": ["billing"]`},
		{"snapshot bind unknown from", `"from": "default"},
        "auth"`, `"from": "env"},
        "auth"`},
		{"snapshot bind missing address", `"bind": {"address": "0.0.0.0:8080", `, `"bind": {`},
		{"snapshot auth unknown mode", `"mode": "bearer"`, `"mode": "open"`},
		{"snapshot auth served bad token", `{"Billing": {"from": "CARAVAN_RPC_SHARED_SECRET"}}`, `{"Billing": {"setting": "X"}}`},
		{"snapshot body limit zero", `"value": 4194304`, `"value": 0`},
		{"snapshot body limit fraction", `"value": 4194304`, `"value": 1.5`},
		{"snapshot callee typo", `"urlFrom": "explicit"`, `"urlfrom": "explicit"`},
		{"snapshot callee unknown mode", `"mode": "http", "url": "http://b:1"`, `"mode": "grpc", "url": "http://b:1"`},
		{"snapshot callee missing token", `"token": null, "timeoutMs"`, `"timeoutMs"`},
		{"snapshot callee bad timeout", `"timeoutMs": 30000`, `"timeoutMs": 0`},
		{"snapshot local unknown reason", `"reason": "self"`, `"reason": "elsewhere"`},
		{"snapshot local extra key", `"reason": "self"}`, `"reason": "self", "url": "http://x:1"}`},
		{"snapshot token unknown key", `"token": null`, `"token": {"value": "s"}`},
	}
	for _, tc := range cases {
		t.Run(tc[0], func(t *testing.T) {
			raw := strings.Replace(minimalSuite, tc[1], tc[2], 1)
			if raw == minimalSuite {
				t.Fatalf("edit %q did not apply", tc[1])
			}
			if _, err := ParseStartupSuite([]byte(raw)); err == nil {
				t.Fatalf("expected the suite to be rejected")
			}
		})
	}
}

// TestHelperStartupFixture is not a test: when the engine tests start this
// binary with --entry, it acts as a small fixture speaking the driver protocol.
func TestHelperStartupFixture(t *testing.T) {
	entry := ""
	for i, a := range os.Args {
		if a == "--entry" && i+1 < len(os.Args) {
			entry = os.Args[i+1]
		}
	}
	if entry == "" {
		t.Skip("helper process only")
	}
	os.Exit(fakeFixture(entry))
}

func fakeFixture(entry string) int {
	var outMu sync.Mutex
	emit := func(event string, fields map[string]any) {
		m := map[string]any{"event": event}
		for k, v := range fields {
			m[k] = v
		}
		raw, _ := json.Marshal(m)
		outMu.Lock()
		fmt.Fprintln(os.Stdout, string(raw))
		outMu.Unlock()
	}
	controls := make(chan string, 16)
	go func() {
		buf := make([]byte, 0, 256)
		one := make([]byte, 1)
		for {
			n, err := os.Stdin.Read(one)
			if n == 1 {
				if one[0] == '\n' {
					controls <- string(buf)
					buf = buf[:0]
				} else {
					buf = append(buf, one[0])
				}
			}
			if err != nil {
				close(controls)
				return
			}
		}
	}()
	switch entry {
	case "refuse":
		fmt.Fprintln(os.Stderr, "caravan-rpc: refused: token-missing: Conformance")
		return 2
	case "garbage":
		fmt.Fprintln(os.Stdout, "not an event")
		return 0
	case "hang":
		time.Sleep(time.Hour)
		return 0
	case "orphan":
		// A grandchild inherits stdout and stderr and outlives this process.
		gc := exec.Command("sleep", "30")
		gc.Stdout, gc.Stderr = os.Stdout, os.Stderr
		if err := gc.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		return 0
	case "main":
		emit("main-entered", nil)
		for c := range controls {
			if c == "main-return" {
				return 0
			}
			if c == "main-raise" {
				return 1
			}
		}
		return 0
	case "serve":
		var mu sync.Mutex
		ready, draining := false, false
		held := make(chan struct{})
		var inflight sync.WaitGroup
		ln, err := net.Listen("tcp", "0.0.0.0:"+os.Getenv("PORT"))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		port := ln.Addr().(*net.TCPAddr).Port
		mux := http.NewServeMux()
		mux.HandleFunc("/_caravan/health", func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			ok := ready && !draining
			mu.Unlock()
			if ok {
				w.WriteHeader(200)
				return
			}
			w.WriteHeader(503)
		})
		mux.HandleFunc("/_caravan/rpc/", func(w http.ResponseWriter, r *http.Request) {
			inflight.Add(1)
			defer inflight.Done()
			if r.Header.Get("Authorization") != "Bearer t" {
				w.WriteHeader(401)
				_, _ = io.WriteString(w, `{"ok":false,"error":{"code":"unauthenticated","message":"x"}}`)
				return
			}
			mu.Lock()
			ok := ready && !draining
			mu.Unlock()
			if !ok {
				w.WriteHeader(503)
				return
			}
			if strings.HasSuffix(r.URL.Path, "/async_echo") {
				emit("call-entered", nil)
				<-held
				_, _ = io.WriteString(w, `{"ok":true,"result":"held"}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"result":null}`)
		})
		// Handle the stop signals before reporting the socket, so a signal sent
		// right after "listening" cannot meet the default action.
		sigs := make(chan os.Signal, 2)
		signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
		go func() { _ = http.Serve(ln, mux) }()
		emit("listening", map[string]any{"address": fmt.Sprintf("0.0.0.0:%d", port), "port": port})
		for {
			select {
			case c, ok := <-controls:
				if !ok {
					controls = nil
					continue
				}
				switch c {
				case "release-ready":
					mu.Lock()
					ready = true
					mu.Unlock()
				case "release-held":
					close(held)
				}
			case <-sigs:
				mu.Lock()
				draining = true
				mu.Unlock()
				go func() {
					<-sigs
					os.Exit(130)
				}()
				done := make(chan struct{})
				go func() { inflight.Wait(); close(done) }()
				for {
					select {
					case <-done:
						time.Sleep(50 * time.Millisecond)
						return 0
					case c, ok := <-controls:
						if !ok {
							controls = nil
						}
						if c == "release-held" {
							close(held)
						}
					}
				}
			}
		}
	}
	return 64
}

func helperCmd() []string {
	return []string{os.Args[0], "-test.run=^TestHelperStartupFixture$", "--"}
}

func intp(v int) *int       { return &v }
func boolp(v bool) *bool    { return &v }
func strp(v string) *string { return &v }

func TestStartupEngineLifecycle(t *testing.T) {
	pc := ProcessCase{
		ID: "lifecycle", Entry: "serve", Settings: map[string]string{"PORT": "{port}"},
		Steps: []Step{
			{Observe: "health", Status: 503},
			{Observe: "rpc", Token: strp("t"), Status: 503},
			{Observe: "rpc", Token: strp("wrong"), Status: 401},
			{Control: "release-ready"},
			{Observe: "health", Status: 200},
			{Call: "held", Token: strp("t")},
			{Signal: "SIGTERM"},
			{Observe: "health", Status: 503},
			{Observe: "rpc", Interface: "Unknown", Token: strp("x"), Status: 401},
			{Control: "release-held"},
			{Observe: "held-call", Status: 200},
		},
		Expect: ProcessExpect{Exit: intp(0), MainEntered: boolp(false), Bound: strp("{port}")},
	}
	if err := runProcessCase(helperCmd(), pc, 5*time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestStartupEngineRefusalAndMain(t *testing.T) {
	refused := ProcessCase{
		ID: "refused", Entry: "refuse", Settings: map[string]string{},
		Expect: ProcessExpect{Exit: intp(2), MainEntered: boolp(false),
			Refusal: &ExpectedRefusal{Code: "token-missing", Names: []string{"Conformance"}}},
	}
	if err := runProcessCase(helperCmd(), refused, 5*time.Second); err != nil {
		t.Fatalf("refusal: %v", err)
	}
	wrong := refused
	wrong.Expect.Refusal = &ExpectedRefusal{Code: "no-provider", Names: []string{"Conformance"}}
	if err := runProcessCase(helperCmd(), wrong, 5*time.Second); err == nil {
		t.Fatal("a different refusal line passed")
	}

	mainCase := ProcessCase{
		ID: "main", Entry: "main", Settings: map[string]string{},
		Steps:  []Step{{Wait: "main-entered"}, {Control: "main-raise"}},
		Expect: ProcessExpect{Exit: intp(1), MainEntered: boolp(true)},
	}
	if err := runProcessCase(helperCmd(), mainCase, 5*time.Second); err != nil {
		t.Fatalf("main: %v", err)
	}
	mainCase.Expect.Exit = intp(0)
	if err := runProcessCase(helperCmd(), mainCase, 5*time.Second); err == nil {
		t.Fatal("a wrong exit status passed")
	}
}

func TestStartupEngineDeadlinesAndProtocolErrors(t *testing.T) {
	hang := ProcessCase{
		ID: "hang", Entry: "hang", Settings: map[string]string{},
		Steps:  []Step{{Wait: "main-entered"}},
		Expect: ProcessExpect{Exit: intp(0), MainEntered: boolp(true)},
	}
	start := time.Now()
	if err := runProcessCase(helperCmd(), hang, 300*time.Millisecond); err == nil {
		t.Fatal("a fixture that never answers passed")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the deadline did not bound the wait")
	}

	garbage := ProcessCase{
		ID: "garbage", Entry: "garbage", Settings: map[string]string{},
		Expect: ProcessExpect{Exit: intp(0), MainEntered: boolp(false)},
	}
	if err := runProcessCase(helperCmd(), garbage, 2*time.Second); err == nil || !strings.Contains(err.Error(), "not an event") {
		t.Fatalf("expected a protocol error, got %v", err)
	}
}

func TestStartupEngineChildEnvironmentIsExplicit(t *testing.T) {
	t.Setenv("CARAVAN_RPC_SHARED_SECRET", "leaked")
	t.Setenv("PORT", "1")
	// The fake serve fixture binds PORT from its own environment: it must get
	// the case's {port}, not the runner's PORT=1, or the bound check fails.
	pc := ProcessCase{
		ID: "env", Entry: "serve", Settings: map[string]string{"PORT": "{port}"},
		Steps:  []Step{{Signal: "SIGTERM"}},
		Expect: ProcessExpect{Exit: intp(0), MainEntered: boolp(false), Bound: strp("{port}")},
	}
	if err := runProcessCase(helperCmd(), pc, 5*time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestStartupEngineGrandchildHoldingPipesDoesNotHang(t *testing.T) {
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("no sleep command")
	}
	pc := ProcessCase{
		ID: "orphan", Entry: "orphan", Settings: map[string]string{},
		Expect: ProcessExpect{Exit: intp(0), MainEntered: boolp(false)},
	}
	start := time.Now()
	if err := runProcessCase(helperCmd(), pc, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("a grandchild holding the pipes kept the case waiting for %s", took)
	}
}

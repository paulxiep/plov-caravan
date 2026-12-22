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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/paulxiep/caravan/conformance/wire"
)

func TestStartupVectorsInRepositoryParse(t *testing.T) {
	suite, err := LoadStartupSuite("../vectors/startup.json")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(suite.Casing) == 0 || len(suite.Resolve) == 0 || len(suite.Process) == 0 || len(suite.Sequence) == 0 || len(suite.Pair) == 0 {
		t.Fatal("expected casing, resolve, process, sequence and pair cases")
	}
	for _, id := range []string{
		"token-setting-only-caller", "token-setting-only-server", "function-auth-unset-is-provider",
		"inproc-entry-on-pure-caller", "phase-serve-provide-after-client",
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
    "settings": {}, "registrations": [{"interface": "Billing", "provided": false, "version": null}],
    "expect": {"outcome": "refusal", "code": "no-provider", "names": ["Billing"]}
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
    "registrations": [{"interface": "Billing", "provided": false, "version": null}],
    "steps": [
      {"resolve": {"phase": "client", "expect": {"outcome": "snapshot", "snapshot": {"callees": {"Billing": {"mode": "local", "reason": "self"}}}}}},
      {"environment": {"CARAVAN_RPC_SHARED_SECRET": ""}},
      {"register": [{"interface": "Billing", "provided": true, "version": null}]},
      {"resolve": {"phase": "serve", "expect": {"outcome": "snapshot", "snapshot": {
        "role": {"kind": "serve", "interfaces": ["Billing"]}, "served": ["Billing"],
        "bind": {"address": "0.0.0.0:8080", "from": "default"},
        "auth": {"mode": "bearer", "from": "default", "served": {"Billing": {"from": "CARAVAN_RPC_SHARED_SECRET"}}},
        "maxBodyBytes": {"value": 4194304, "from": "default"},
        "clients": {"Billing": {"mode": "http", "url": "http://b:1", "urlFrom": "explicit", "token": null, "timeoutMs": 30000}}
      }}}}
    ]
  }],
  "pair": [{
    "id": "q1", "description": "d",
    "provider": {"settings": {"CARAVAN_RPC_BIND_ADDR": "127.0.0.1:{port}", "CARAVAN_RPC_TOKEN_CONFORMANCE": "t"}},
    "caller": {"settings": {"CARAVAN_RPC_PEER_CONFORMANCE": "http://127.0.0.1:{peer}"}},
    "expect": {
      "observed": {"authorization": null, "status": 401},
      "reported": {"outcome": "error", "category": "auth", "status": 401, "code": "unauthenticated"}
    }
  }, {
    "id": "q2", "description": "d",
    "provider": {"settings": {"PORT": "{port}", "CARAVAN_RPC_TOKEN_CONFORMANCE": "t"}},
    "caller": {"settings": {"CARAVAN_RPC_PEER_CONFORMANCE": "http://127.0.0.1:{peer}", "CARAVAN_RPC_TOKEN_CONFORMANCE": "t"}},
    "expect": {"observed": {"authorization": "Bearer t", "status": 200}, "reported": {"outcome": "ok", "result": "pong"}}
  }]
}`

func TestStartupVectorsMinimalParses(t *testing.T) {
	if _, err := ParseStartupSuite([]byte(minimalSuite)); err != nil {
		t.Fatal(err)
	}
}

// TestStartupVectorsKnowDescriptionCodes: checks 15 and 16 are refusal codes a
// resolve or process case may expect; a near miss is still unknown.
func TestStartupVectorsKnowDescriptionCodes(t *testing.T) {
	for _, code := range []string{"description-invalid", "description-mismatch"} {
		for _, at := range []string{`"code": "no-provider"`, `"code": "token-missing"`} {
			text := strings.Replace(minimalSuite, at, `"code": "`+code+`"`, 1)
			if _, err := ParseStartupSuite([]byte(text)); err != nil {
				t.Errorf("%s in place of %s: %v", code, at, err)
			}
		}
	}
	text := strings.Replace(minimalSuite, `"code": "no-provider"`, `"code": "description-missing"`, 1)
	if _, err := ParseStartupSuite([]byte(text)); err == nil || !strings.Contains(err.Error(), "unknown refusal code") {
		t.Errorf("description-missing: got %v, want an unknown refusal code", err)
	}
}

// TestStartupVectorsKnowSignalsUnavailable: check 17 is a refusal code a resolve
// or process case may expect.
func TestStartupVectorsKnowSignalsUnavailable(t *testing.T) {
	for _, at := range []string{`"code": "no-provider"`, `"code": "token-missing"`} {
		text := strings.Replace(minimalSuite, at, `"code": "signals-unavailable"`, 1)
		if _, err := ParseStartupSuite([]byte(text)); err != nil {
			t.Errorf("signals-unavailable in place of %s: %v", at, err)
		}
	}
	text := strings.Replace(minimalSuite, `"code": "no-provider"`, `"code": "signal-unavailable"`, 1)
	if _, err := ParseStartupSuite([]byte(text)); err == nil || !strings.Contains(err.Error(), "unknown refusal code") {
		t.Errorf("signal-unavailable: got %v, want an unknown refusal code", err)
	}
}

// TestStartupRefusesLocalOnly: a registration is {interface, provided,
// version}, so a localOnly member is an unknown field, and local-only is not a
// refusal code.
func TestStartupRefusesLocalOnly(t *testing.T) {
	cases := []struct{ name, old, new, want string }{
		{"registration with localOnly", `{"interface": "Billing", "provided": false`,
			`{"interface": "Billing", "localOnly": false, "provided": false`, `unknown field "localOnly"`},
		{"refusal code local-only", `"code": "no-provider"`, `"code": "local-only"`, "unknown refusal code"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := strings.Replace(minimalSuite, tc.old, tc.new, 1)
			if text == minimalSuite {
				t.Fatalf("edit %q did not apply", tc.old)
			}
			if _, err := ParseStartupSuite([]byte(text)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

// TestStartupRegistrationVersionBound: a registration's version follows the
// wire's interface version grammar, bound included.
func TestStartupRegistrationVersionBound(t *testing.T) {
	accepted := []string{"0.0.0", "1.2.9007199254740991", "9007199254740991.9007199254740991.9007199254740991"}
	refused := []string{"1.2.9007199254740992", "1.9007199254740992.0", "1.2.10000000000000000", "01.2.0", "1.2"}
	cases := map[string]bool{}
	for _, v := range accepted {
		cases[v] = true
	}
	for _, v := range refused {
		cases[v] = false
	}
	for version, valid := range cases {
		text := strings.Replace(minimalSuite, `"provided": false, "version": null`, `"provided": false, "version": "`+version+`"`, 1)
		_, err := ParseStartupSuite([]byte(text))
		if valid && err != nil {
			t.Errorf("version %s: %v", version, err)
		}
		if !valid && (err == nil || !strings.Contains(err.Error(), "version must be null or M.n.p")) {
			t.Errorf("version %s: got %v, want a version error", version, err)
		}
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
		{"unknown refusal code", `"code": "no-provider"`, `"code": "local-forbidden"`},
		{"unsorted names", `"names": ["Billing"]`, `"names": ["Billing", "Accounts"]`},
		{"duplicate id", `"id": "p1"`, `"id": "r1"`},
		{"registration missing field", `"provided": false, "version": null`, `"provided": false`},
		{"registration bad version", `"version": null`, `"version": "1.0"`},
		{"unknown snapshot key", `"expect": {"outcome": "refusal", "code": "no-provider", "names": ["Billing"]}`,
			`"expect": {"outcome": "snapshot", "snapshot": {"roles": {}}}`},
		{"snapshot with code", `"expect": {"outcome": "refusal", "code": "no-provider", "names": ["Billing"]}`,
			`"expect": {"outcome": "snapshot", "snapshot": {"served": []}, "code": "no-provider"}`},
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
		{"sequence empty register", `{"register": [{"interface": "Billing", "provided": true, "version": null}]}`,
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
		{"misspelt pair", `"pair": [{`, `"pairs": [{`},
		{"null resolve setting", `"settings": {}, "registrations"`, `"settings": {"CARAVAN_RPC_ROLE": null}, "registrations"`},
		{"null process setting", `{"PORT": "{port}"}`, `{"PORT": null}`},
		{"null setting named like a nullable key", `{"PORT": "{port}"}`, `{"PORT": "{port}", "token": null}`},
		{"number as a setting", `{"PORT": "{port}"}`, `{"PORT": 1}`},
		{"null sequence setting", `"CARAVAN_RPC_SHARED_SECRET": "s"}`, `"CARAVAN_RPC_SHARED_SECRET": null}`},
		{"null sequence environment value", `{"environment": {"CARAVAN_RPC_SHARED_SECRET": ""}}`, `{"environment": {"CARAVAN_RPC_SHARED_SECRET": null}}`},
		{"null pair provider setting", `"CARAVAN_RPC_TOKEN_CONFORMANCE": "t"}},
    "caller"`, `"CARAVAN_RPC_TOKEN_CONFORMANCE": null}},
    "caller"`},
		{"null pair caller setting", `"caller": {"settings": {"CARAVAN_RPC_PEER_CONFORMANCE": "http://127.0.0.1:{peer}"}}`,
			`"caller": {"settings": {"CARAVAN_RPC_PEER_CONFORMANCE": "http://127.0.0.1:{peer}", "CARAVAN_RPC_TOKEN_CONFORMANCE": null}}`},
		{"null step action beside another", `{"control": "release-ready"}`, `{"control": "release-ready", "wait": null}`},
		{"null step interface", `{"observe": "health", "status": 200}`, `{"observe": "health", "status": 200, "interface": null}`},
		{"null refusal name", `"names": ["Billing"]`, `"names": [null]`},
		{"null cli argument", `"args": ["--impl", "{impl}"`, `"args": [null, "--impl", "{impl}"`},
		{"null description", `"id": "r1", "description": "d"`, `"id": "r1", "description": null`},
		{"null explicit client url", `"settings": {}, "registrations"`, `"settings": {}, "explicit": {"clients": {"Billing": {"url": null}}}, "registrations"`},
		{"explicit client token null in a resolve", `"settings": {}, "registrations"`, `"settings": {}, "explicit": {"clients": {"Billing": {"token": null}}}, "registrations"`},
		{"explicit serve maxBodyBytes null in a resolve", `"phase": "client",
    "settings": {}, "registrations"`, `"phase": "serve",
    "settings": {}, "explicit": {"serve": {"maxBodyBytes": null}}, "registrations"`},
		{"explicit client token null in a sequence step", `{"resolve": {"phase": "client", "expect"`, `{"resolve": {"phase": "client", "explicit": {"clients": {"Billing": {"token": null}}}, "expect"`},
		{"explicit serve maxBodyBytes null in a sequence step", `{"resolve": {"phase": "serve", "expect"`, `{"resolve": {"phase": "serve", "explicit": {"serve": {"maxBodyBytes": null}}, "expect"`},
		{"pair reported code null", `"code": "unauthenticated"`, `"code": null`},
		{"pair reported category null", `"category": "auth"`, `"category": null`},
		{"pair unknown field", `"id": "q1",`, `"id": "q1", "mode": "x",`},
		{"pair missing description", `"id": "q1", "description": "d",`, `"id": "q1",`},
		{"pair blank description", `"id": "q1", "description": "d"`, `"id": "q1", "description": " "`},
		{"pair duplicate id", `"id": "q1"`, `"id": "r1"`},
		{"pair provider unknown key", `"provider": {"settings": {"CARAVAN_RPC_BIND_ADDR"`, `"provider": {"args": [], "settings": {"CARAVAN_RPC_BIND_ADDR"`},
		{"pair provider settings null", `"provider": {"settings": {"CARAVAN_RPC_BIND_ADDR": "127.0.0.1:{port}", "CARAVAN_RPC_TOKEN_CONFORMANCE": "t"}}`, `"provider": {"settings": null}`},
		{"pair caller missing settings", `"caller": {"settings": {"CARAVAN_RPC_PEER_CONFORMANCE": "http://127.0.0.1:{peer}"}}`, `"caller": {}`},
		{"pair bad setting name", `{"CARAVAN_RPC_BIND_ADDR": "127.0.0.1:{port}"`, `{"BAD-NAME": "x", "CARAVAN_RPC_BIND_ADDR": "127.0.0.1:{port}"`},
		{"pair provider without port", `"127.0.0.1:{port}"`, `"127.0.0.1:9000"`},
		{"pair port outside the bind settings", `{"CARAVAN_RPC_BIND_ADDR": "127.0.0.1:{port}", "CARAVAN_RPC_TOKEN_CONFORMANCE": "t"}`,
			`{"CARAVAN_RPC_BIND_ADDR": "127.0.0.1:9000", "CARAVAN_RPC_TOKEN_CONFORMANCE": "{port}"}`},
		{"pair peer in provider", `"127.0.0.1:{port}"`, `"127.0.0.1:{port}{peer}"`},
		{"pair port in caller", `"http://127.0.0.1:{peer}"`, `"http://127.0.0.1:{peer}{port}"`},
		{"pair caller without peer", `"http://127.0.0.1:{peer}"`, `"http://127.0.0.1:9000"`},
		{"pair unknown placeholder", `"http://127.0.0.1:{peer}"`, `"http://127.0.0.1:{peer}{port2}"`},
		{"pair expect unknown key", `"expect": {
      "observed"`, `"expect": {"timeout": 1,
      "observed"`},
		{"pair missing reported", `"reported": {"outcome": "error"`, `"reporte": {"outcome": "error"`},
		{"pair observed status too high", `"authorization": null, "status": 401}`, `"authorization": null, "status": 600}`},
		{"pair observed status too low", `"authorization": null, "status": 401}`, `"authorization": null, "status": 99}`},
		{"pair observed status fraction", `"authorization": null, "status": 401}`, `"authorization": null, "status": 401.5}`},
		{"pair observed status null", `"authorization": null, "status": 401}`, `"authorization": null, "status": null}`},
		{"pair observed missing authorization", `"authorization": null, "status": 401}`, `"status": 401}`},
		{"pair observed authorization not a string", `"authorization": null`, `"authorization": 5`},
		{"pair observed unknown key", `"authorization": null,`, `"authorization": null, "body": "",`},
		{"pair reported unknown outcome", `"reported": {"outcome": "error"`, `"reported": {"outcome": "refusal"`},
		{"pair reported error missing code", `"status": 401, "code": "unauthenticated"}`, `"status": 401}`},
		{"pair reported error missing status", `"category": "auth", "status": 401,`, `"category": "auth",`},
		{"pair reported error missing category", `"category": "auth", `, ``},
		{"pair reported unknown category", `"category": "auth"`, `"category": "network"`},
		{"pair reported status fraction", `"category": "auth", "status": 401`, `"category": "auth", "status": 401.5`},
		{"pair reported status string", `"category": "auth", "status": 401`, `"category": "auth", "status": "401"`},
		{"pair reported code not a string", `"code": "unauthenticated"`, `"code": 7`},
		{"pair reported error with result", `"code": "unauthenticated"}`, `"code": "unauthenticated", "result": null}`},
		{"pair reported error with message", `"code": "unauthenticated"}`, `"code": "unauthenticated", "message": "x"}`},
		{"pair reported ok without result", `{"outcome": "ok", "result": "pong"}`, `{"outcome": "ok"}`},
		{"pair reported ok with error keys", `{"outcome": "ok", "result": "pong"}`, `{"outcome": "ok", "result": "pong", "status": 200}`},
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

func TestStartupVectorsPairAccepts(t *testing.T) {
	// Each case is {name, text to replace, replacement}; each edit must parse.
	cases := [][3]string{
		{"ok with a null result", `"result": "pong"`, `"result": null`},
		{"transport error with status 0", `"category": "auth", "status": 401`, `"category": "transport", "status": 0`},
		{"empty code", `"code": "unauthenticated"`, `"code": ""`},
		{"port in another setting too", `"CARAVAN_RPC_BIND_ADDR": "127.0.0.1:{port}", "CARAVAN_RPC_TOKEN_CONFORMANCE": "t"`,
			`"CARAVAN_RPC_BIND_ADDR": "127.0.0.1:{port}", "CARAVAN_RPC_TOKEN_CONFORMANCE": "t{port}"`},
	}
	for _, tc := range cases {
		t.Run(tc[0], func(t *testing.T) {
			raw := strings.Replace(minimalSuite, tc[1], tc[2], 1)
			if raw == minimalSuite {
				t.Fatalf("edit %q did not apply", tc[1])
			}
			if _, err := ParseStartupSuite([]byte(raw)); err != nil {
				t.Fatal(err)
			}
		})
	}
	// A pair section, when given, is neither empty nor null.
	i := strings.Index(minimalSuite, `"pair": [`)
	for _, section := range []string{`"pair": []}`, `"pair": null}`} {
		if _, err := ParseStartupSuite([]byte(minimalSuite[:i] + section)); err == nil {
			t.Fatalf("accepted %s", section)
		}
	}
}

func TestStartupVectorsNullableKeysAccept(t *testing.T) {
	// Each edit puts null or arbitrary JSON where it has a meaning.
	cases := [][3]string{
		{"step token null", `{"observe": "health", "status": 200}`, `{"observe": "rpc", "token": null, "status": 200}`},
		{"wait fields hold any JSON", `{"control": "release-ready"}`, `{"wait": "listening", "fields": {"x": null, "y": [null]}}, {"control": "release-ready"}`},
		{"snapshot token and maxBodyBytes null", `"maxBodyBytes": {"value": 4194304, "from": "default"}`, `"maxBodyBytes": null`},
		{"explicit arguments given in a sequence step", `{"resolve": {"phase": "client", "expect"`, `{"resolve": {"phase": "client", "explicit": {"clients": {"Billing": {"token": "t"}}}, "expect"`},
		{"ok result holds any JSON", `"result": "pong"`, `"result": [null, {"a": null}]`},
	}
	for _, tc := range cases {
		t.Run(tc[0], func(t *testing.T) {
			raw := strings.Replace(minimalSuite, tc[1], tc[2], 1)
			if raw == minimalSuite {
				t.Fatalf("edit %q did not apply", tc[1])
			}
			if _, err := ParseStartupSuite([]byte(raw)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestStartupVectorsWithoutPairSection: a file without a pair section, as
// the vectors were before pair cases, loads for process mode; pair mode on it
// fails with a message naming the missing section.
func TestStartupVectorsWithoutPairSection(t *testing.T) {
	raw, err := os.ReadFile("../vectors/startup.json")
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	delete(top, "pair")
	withoutPair, _ := json.Marshal(top)
	suite, err := ParseStartupSuite(withoutPair)
	if err != nil {
		t.Fatalf("a file without a pair section was rejected: %v", err)
	}
	if len(suite.Process) == 0 {
		t.Fatal("no process cases")
	}
	err = runStartupPairCases(suite, "provider", "caller", time.Second)
	if err == nil || !strings.Contains(err.Error(), `no "pair" section`) {
		t.Fatalf("pair mode without pair cases: %v", err)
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
	// --touch-file <path> leaves a mark that this child was started.
	for i, a := range os.Args {
		if a == "--touch-file" && i+1 < len(os.Args) {
			_ = os.WriteFile(os.Args[i+1], nil, 0o600)
		}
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
		writeRawLines(0)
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
		var mu, logMu sync.Mutex
		ready, draining := false, false
		held := make(chan struct{})
		var inflight sync.WaitGroup
		bindPort := os.Getenv("PORT")
		if bindPort == "" {
			bindPort = "8080" // the default an SDK binds
		}
		ln, err := net.Listen("tcp", "0.0.0.0:"+bindPort)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		port := ln.Addr().(*net.TCPAddr).Port
		// answer writes one whole answer, as the contract asks for.
		answer := func(w http.ResponseWriter, status int, body string) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(wire.HeaderWireVersion, wire.Version)
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}
		failure := func(w http.ResponseWriter, status int, code string) {
			answer(w, status, `{"ok":false,"error":{"code":"`+code+`","message":"x"}}`)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/_caravan/health", func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			ok := ready && !draining
			mu.Unlock()
			if ok {
				answer(w, 200, `{"ok":true}`)
				return
			}
			failure(w, 503, wire.CodeUnavailable)
		})
		mux.HandleFunc("/_caravan/rpc/", func(w http.ResponseWriter, r *http.Request) {
			inflight.Add(1)
			defer inflight.Done()
			// A described fixture (FAKE_IFACE set) serves Conformance under
			// that identity only; every other interface keeps its bare name.
			// FAKE_LOG, when set, receives "<path interface> <header>" for
			// every request, so a test sees what was sent.
			header := r.Header.Get("X-Caravan-Rpc-Interface")
			named := strings.Split(strings.TrimPrefix(r.URL.Path, "/_caravan/rpc/"), "/")[0]
			if log := os.Getenv("FAKE_LOG"); log != "" {
				logMu.Lock()
				f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
				fmt.Fprintf(f, "%s %s\n", named, header)
				f.Close()
				logMu.Unlock()
			}
			wantHeader := named
			if want := os.Getenv("FAKE_IFACE"); want != "" && named == "Conformance" {
				wantHeader = want
			}
			if header != wantHeader {
				failure(w, 400, wire.CodeInterfaceMismatch)
				return
			}
			if r.Header.Get("Authorization") != "Bearer t" {
				failure(w, 401, wire.CodeUnauthenticated)
				return
			}
			mu.Lock()
			ok := ready && !draining
			mu.Unlock()
			if !ok {
				failure(w, 503, wire.CodeUnavailable)
				return
			}
			if strings.HasSuffix(r.URL.Path, "/async_echo") {
				emit("call-entered", nil)
				<-held
				answer(w, 200, `{"ok":true,"result":"held"}`)
				return
			}
			answer(w, 200, `{"ok":true,"result":null}`)
		})
		// Handle the stop signals before reporting the socket, so a signal sent
		// right after "listening" cannot meet the default action.
		sigs := make(chan os.Signal, 2)
		signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
		var handler http.Handler = mux
		if spec := os.Getenv("FAKE_BREAK"); spec != "" {
			handler = breakAnswers(mux, spec)
		}
		go func() { _ = http.Serve(ln, handler) }()
		if !writeRawLines(port) {
			emit("listening", map[string]any{"address": fmt.Sprintf("0.0.0.0:%d", port), "port": port})
		}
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

// runProcessCase is the bare run of one case.
func runProcessCase(cmd []string, pc ProcessCase, wait time.Duration) error {
	return runProcessCaseAs(cmd, pc, wait, "")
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

// writeRawLines writes the lines of CARAVAN_TEST_RAW_LINES, as they are, with
// {port} replaced by port, for the cases that test how the runner reads the
// lines a fixture writes. It reports whether there were any.
func writeRawLines(port int) bool {
	raw := os.Getenv("CARAVAN_TEST_RAW_LINES")
	if raw == "" {
		return false
	}
	fmt.Println(strings.ReplaceAll(raw, "{port}", strconv.Itoa(port)))
	return true
}

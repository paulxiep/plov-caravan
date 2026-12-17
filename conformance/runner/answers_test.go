package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
)

// answerFaults are the ways an answer breaks the contract, each with a part of
// the reason the runner must give for it.
var answerFaults = map[string]string{
	"name-twice":       "a name is given twice",
	"inner-name-twice": "a name is given twice",
	"half-pair":        "half of a surrogate pair",
	"bad-utf8":         "invalid UTF-8",
	"too-deep":         "256",
	"after-end":        "broken HTTP",
	"empty":            "broken HTTP",
	"extra-member":     "only",
	"other-kind":       `"ok"`,
	"no-version":       wire.HeaderWireVersion,
	"other-type":       "Content-Type",
	"cut":              "unexpected EOF",
}

// answerBody is the body of an answer to path with that status and fault;
// every fault but those of the body is none here.
func answerBody(path string, status int, fault string) string {
	// value is where a fault inside the envelope goes.
	value := map[string]string{
		"inner-name-twice": `{"k":1,"k":1}`,
		"half-pair":        `"\ud800"`,
		"bad-utf8":         "\"\xff\"",
		"too-deep":         strings.Repeat("[", 256) + strings.Repeat("]", 256),
	}[fault]
	var body string
	switch {
	case status != http.StatusOK:
		body = `{"ok":false,"error":{"code":"` + errorCodes[status][0] + `","message":"m"}}`
		if value != "" {
			body = strings.TrimSuffix(body, "}}") + `,"details":` + value + "}}"
		}
	case strings.HasSuffix(path, "/health"):
		body = `{"ok":true}`
		if value != "" {
			body = `{"ok":true,"k":` + value + "}"
		}
	default:
		if value == "" {
			value = map[bool]string{true: `"` + pairCallText + `"`, false: "null"}[strings.HasSuffix(path, "/async_echo")]
		}
		body = `{"ok":true,"result":` + value + "}"
	}
	ok := strings.HasPrefix(body, `{"ok":true`)
	switch fault {
	case "name-twice":
		body = fmt.Sprintf(`{"ok":%v,`, ok) + body[1:]
	case "after-end":
		body += "{}"
	case "empty":
		body = ""
	case "extra-member":
		body = strings.TrimSuffix(body, "}") + `,"k":1}`
	case "other-kind":
		body = strings.Replace(body, fmt.Sprint(ok), fmt.Sprint(!ok), 1)
	}
	return body
}

// breakAnswers passes h's answers on, but replaces those that spec names:
// "<end of the path>,<status>,<status to send instead>,<fault>,<first or every>".
// The fault "none" sends a whole answer.
func breakAnswers(h http.Handler, spec string) http.Handler {
	f := strings.Split(spec, ",")
	from, err1 := strconv.Atoi(f[1])
	to, err2 := strconv.Atoi(f[2])
	if len(f) != 5 || err1 != nil || err2 != nil {
		panic("bad fault " + spec)
	}
	fault := f[3]
	var replaced atomic.Int64
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		status, body := rec.Code, rec.Body.String()
		for name, values := range rec.Header() {
			w.Header()[name] = values
		}
		if strings.HasSuffix(r.URL.Path, f[0]) && status == from && (replaced.Add(1) == 1 || f[4] == "every") {
			held := strings.Contains(body, `"held"`)
			status, body = to, answerBody(r.URL.Path, to, fault)
			if held {
				body = strings.Replace(body, `"`+pairCallText+`"`, `"held"`, 1)
			}
			w.Header().Del("Content-Length")
			switch fault {
			case "no-version":
				w.Header().Del(wire.HeaderWireVersion)
			case "other-type":
				w.Header().Set("Content-Type", "text/plain")
			case "cut":
				// The body is whole, but the server said it is longer.
				w.Header().Set("Content-Length", strconv.Itoa(len(body)+1))
			}
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

// wantReason runs run for every fault: each must fail for its reason, and a
// whole answer in the same place must pass.
func wantReason(t *testing.T, reasons map[string]string, run func(fault string) error) {
	t.Helper()
	t.Run("none", func(t *testing.T) {
		t.Parallel()
		if err := run("none"); err != nil {
			t.Errorf("a whole answer: %v", err)
		}
	})
	for fault, reason := range reasons {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			if err := run(fault); err == nil || !strings.Contains(err.Error(), reason) {
				t.Errorf("got %v, want a failure naming %q", err, reason)
			}
		})
	}
}

// Every answer a start-up process case observes is checked whole, whether its
// step expects that status or still waits for another.
func TestStartupProcessRefusesBrokenAnswers(t *testing.T) {
	ready, stop := Step{Control: "release-ready"}, Step{Signal: "SIGTERM"}
	held := func(status int) []Step {
		return []Step{ready, {Observe: "health", Status: 200}, {Call: "held", Token: strp("t")}, {Control: "release-held"},
			{Observe: "held-call", Status: status}, stop}
	}
	for _, tc := range []struct {
		name, answer, times string
		steps               []Step
	}{
		{"health 200", "/health,200,200", "every", []Step{ready, {Observe: "health", Status: 200}, stop}},
		{"health 503", "/health,503,503", "every", []Step{{Observe: "health", Status: 503}, stop}},
		{"health 503 before 200", "/health,200,503", "first", []Step{ready, {Observe: "health", Status: 200}, stop}},
		{"call 200", "/ping,200,200", "every", []Step{ready, {Observe: "rpc", Token: strp("t"), Status: 200}, stop}},
		{"call 401", "/ping,401,401", "every", []Step{{Observe: "rpc", Token: strp("wrong"), Status: 401}, stop}},
		{"call 503", "/ping,503,503", "every", []Step{{Observe: "rpc", Token: strp("t"), Status: 503}, stop}},
		{"call 503 before 200", "/ping,200,503", "first", []Step{ready, {Observe: "rpc", Token: strp("t"), Status: 200}, stop}},
		{"held call 200", "/async_echo,200,200", "every", held(200)},
		{"held call 503", "/async_echo,200,503", "every", held(503)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantReason(t, answerFaults, func(fault string) error {
				return runProcessCase(helperCmd(), ProcessCase{
					ID: "broken", Entry: "serve",
					Settings: map[string]string{"PORT": "{port}", "FAKE_BREAK": tc.answer + "," + fault + "," + tc.times},
					Steps:    tc.steps,
					Expect:   ProcessExpect{Exit: intp(0), MainEntered: boolp(false), Bound: strp("{port}")},
				}, 10*time.Second)
			})
		})
	}
}

// The caller reports what the case expects, so only the relayed answer shows
// the fault.
func TestStartupPairRefusesBrokenRelayedAnswers(t *testing.T) {
	cases := repositoryPairCases(t)
	reasons := map[string]string{}
	for fault, reason := range answerFaults {
		reasons[fault] = reason
	}
	reasons["cut"] = "relayed response: broken HTTP" // the relay keeps no part of such a body
	for id, answer := range map[string]string{
		"pair-token-from-settings": "/async_echo,200,200",
		"pair-token-wrong":         "/async_echo,401,401",
	} {
		t.Run(id, func(t *testing.T) {
			wantReason(t, reasons, func(fault string) error {
				return runPairCase(pairHelper("provider-break:"+answer+","+fault+",every"), pairHelper("caller-as-expected"), cases[id], 10*time.Second)
			})
		})
	}
}

// A server whose first readiness answer is broken fails every mode that waits
// for it, though the next answer would be good.
func TestReadinessRefusesABrokenAnswer(t *testing.T) {
	const vectors = "../vectors/wire-v2.json"
	suite, err := peer.LoadVectorSuite(vectors)
	if err != nil {
		t.Fatal(err)
	}
	pc := repositoryPairCases(t)["pair-token-from-settings"]
	for _, status := range []string{"200", "503"} {
		server := func(fault string) string { return "break:/health,200," + status + "," + fault + ",first" }
		wire := func(fault string) string { return strings.Join(portHelperCmd("wire-"+server(fault)), " ") }
		t.Run("start-up pair "+status, func(t *testing.T) {
			wantReason(t, answerFaults, func(fault string) error {
				return runPairCase(pairHelper("provider-"+server(fault)), pairHelper("caller-honest"), pc, 10*time.Second)
			})
		})
		t.Run("server command "+status, func(t *testing.T) {
			wantReason(t, answerFaults, func(fault string) error {
				return runServerCmd(suite, wire(fault), 10*time.Second, nil, nil)
			})
		})
		t.Run("pair "+status, func(t *testing.T) {
			for fault, reason := range answerFaults {
				t.Run(fault, func(t *testing.T) {
					t.Parallel()
					// The caller is not started, since the server is never ready.
					err := runPair(suite, vectors, "go:unused=go:"+wire(fault), 10*time.Second, nil)
					if err == nil || !strings.Contains(err.Error(), reason) {
						t.Errorf("got %v, want a failure naming %q", err, reason)
					}
				})
			}
		})
	}
}

// Each status has its own codes, and one without any is no answer at all.
func TestAnswerCodeBelongsToItsStatus(t *testing.T) {
	header := http.Header{"Content-Type": {"application/json; charset=utf-8"}, wire.HeaderWireVersion: {wire.Version}}
	answer := func(status int, code string) httpAnswer {
		return httpAnswer{status: status, header: header, body: []byte(`{"ok":false,"error":{"code":"` + code + `","message":""}}`)}
	}
	codes := map[string]bool{"Declared": true}
	for _, allowed := range errorCodes {
		for _, code := range allowed {
			codes[code] = true
		}
	}
	for status, allowed := range errorCodes {
		for code := range codes {
			want := strings.Contains(" "+strings.Join(allowed, " ")+" ", " "+code+" ")
			got, err := answer(status, code).checkError()
			if (err == nil) != want || want && got != code {
				t.Errorf("%d %s: got %q, %v", status, code, got, err)
			}
		}
	}
	for _, status := range []int{201, 204, 302, 307, 403, 502, 504} {
		if _, err := answer(status, wire.CodeInternal).checkError(); err == nil {
			t.Errorf("%d: accepted", status)
		}
	}
	for _, status := range []int{400, 401, 404, 500} {
		if err := answer(status, errorCodes[status][0]).checkHealth(); err == nil {
			t.Errorf("health %d: accepted", status)
		}
	}
	if err := answer(503, wire.CodeInternal).checkHealth(); err == nil {
		t.Error("health 503 with another code: accepted")
	}
}

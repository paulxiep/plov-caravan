package main

// Pair cases (the "pair" section of vectors/startup.json) and the runner's
// pair mode (--startup-provider-cmd with --startup-caller-cmd). Per case the
// runner starts a provider and a caller as two fresh children, each with only
// its own settings plus PATH and HOME, and holds a recording relay between
// them. The caller learns the relay's address and its token from its settings
// alone, makes one call and reports what it got as one JSON line. The runner
// only observes: it checks the line against the case's "reported" outcome and
// the one exchange the relay saw against its "observed" request and status.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
)

// The one call every caller makes (startup-driver.md, "Pair cases").
const (
	pairCallPath = wire.PathPrefix + "Conformance/async_echo"
	pairCallText = "pong"
)

var pairCategories = map[string]bool{"auth": true, "contract": true, "remote": true, "transport": true}

// PairSide is one child of a pair case: the provider or the caller.
type PairSide struct {
	Settings map[string]string `json:"settings"`
}

// PairObserved is what the relay must see: the request's Authorization value
// (nil: no Authorization field) and the provider's response status.
type PairObserved struct {
	Authorization *string `json:"authorization"`
	Status        int     `json:"status"`
}

// PairExpect holds the relay's observation and the caller's reported outcome.
// Reported is kept raw: its keys depend on its outcome, and each key given is
// compared with the caller's line.
type PairExpect struct {
	Observed PairObserved               `json:"observed"`
	Reported map[string]json.RawMessage `json:"reported"`
}

type PairCase struct {
	ID          string     `json:"id"`
	Description string     `json:"description"`
	Provider    PairSide   `json:"provider"`
	Caller      PairSide   `json:"caller"`
	Expect      PairExpect `json:"expect"`
}

// ---------------------------------------------------------------------------
// Loader
// ---------------------------------------------------------------------------

// requirePairKeys checks, before the struct decode, every key whose absence or
// null the decode cannot see. Unknown keys are left to the decode.
func requirePairKeys(raw json.RawMessage) error {
	var cases []json.RawMessage
	if err := json.Unmarshal(raw, &cases); err != nil {
		return errors.New(`startup vectors: "pair" must be an array of objects`)
	}
	nonNull := func(obj map[string]json.RawMessage, keys ...string) error {
		for _, k := range keys {
			if isNull(obj[k]) {
				return fmt.Errorf("%q must not be null", k)
			}
		}
		return nil
	}
	for i, rc := range cases {
		pc, err := strictObject(rc, []string{"id", "description", "provider", "caller", "expect"}, nil)
		if err == nil {
			err = nonNull(pc, "id", "description", "provider", "caller", "expect")
		}
		if err != nil {
			return fmt.Errorf("pair[%d]: %w", i, err)
		}
		for _, side := range []string{"provider", "caller"} {
			obj, err := strictObject(pc[side], []string{"settings"}, nil)
			if err == nil {
				err = nonNull(obj, "settings")
			}
			if err != nil {
				return fmt.Errorf("pair[%d].%s: %w", i, side, err)
			}
		}
		expect, err := strictObject(pc["expect"], []string{"observed", "reported"}, nil)
		if err == nil {
			err = nonNull(expect, "observed", "reported")
		}
		if err != nil {
			return fmt.Errorf("pair[%d].expect: %w", i, err)
		}
		observed, err := strictObject(expect["observed"], []string{"authorization", "status"}, nil)
		if err == nil {
			err = nonNull(observed, "status")
		}
		if err != nil {
			return fmt.Errorf("pair[%d].expect.observed: %w", i, err)
		}
	}
	return nil
}

// pairPlaceholders checks that every placeholder in settings is allowed, and
// returns the names of the settings that hold allowed.
func pairPlaceholders(settings map[string]string, allowed string) ([]string, error) {
	var holders []string
	for name, value := range settings {
		found := false
		for _, p := range startupPlaceholder.FindAllString(value, -1) {
			if p != allowed {
				return nil, fmt.Errorf("setting %s: placeholder %q is not allowed here", name, p)
			}
			found = true
		}
		if found {
			holders = append(holders, name)
		}
	}
	return holders, nil
}

func validatePairCase(pc PairCase) error {
	if strings.TrimSpace(pc.Description) == "" {
		return errors.New("description is required")
	}
	if err := validateSettings(pc.Provider.Settings); err != nil {
		return fmt.Errorf("provider: %w", err)
	}
	if err := validateSettings(pc.Caller.Settings); err != nil {
		return fmt.Errorf("caller: %w", err)
	}
	holders, err := pairPlaceholders(pc.Provider.Settings, "{port}")
	if err != nil {
		return fmt.Errorf("provider: %w", err)
	}
	bindsPort := false
	for _, name := range holders {
		bindsPort = bindsPort || name == "PORT" || name == "CARAVAN_RPC_BIND_ADDR"
	}
	if !bindsPort {
		return errors.New("provider: {port} must appear in PORT or CARAVAN_RPC_BIND_ADDR")
	}
	holders, err = pairPlaceholders(pc.Caller.Settings, "{peer}")
	if err != nil {
		return fmt.Errorf("caller: %w", err)
	}
	if len(holders) == 0 {
		return errors.New("caller: {peer} must appear in a setting")
	}
	if st := pc.Expect.Observed.Status; st < 100 || st > 599 {
		return fmt.Errorf("expect.observed.status %d is not an HTTP status", st)
	}
	if err := validateReported(pc.Expect.Reported); err != nil {
		return fmt.Errorf("expect.reported: %w", err)
	}
	return nil
}

// validateReported checks an expected outcome: ok with a result, or error with
// a category, a status and a code. The message is never compared, so it is not
// given.
func validateReported(reported map[string]json.RawMessage) error {
	raw, err := json.Marshal(reported)
	if err != nil {
		return err
	}
	var head struct {
		Outcome string `json:"outcome"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return errors.New("outcome must be a string")
	}
	switch head.Outcome {
	case "ok":
		_, err := strictObject(raw, []string{"outcome", "result"}, nil)
		return err
	case "error":
		obj, err := strictObject(raw, []string{"outcome", "category", "status", "code"}, nil)
		if err != nil {
			return err
		}
		return validateErrorFields(obj)
	default:
		return fmt.Errorf("unknown outcome %q", head.Outcome)
	}
}

// validateErrorFields checks the category, status and code of an error
// outcome, in the vectors or on a caller's line.
func validateErrorFields(obj map[string]json.RawMessage) error {
	if !jsonStringIn(obj["category"], pairCategories) {
		return fmt.Errorf("unknown category %s", obj["category"])
	}
	// A JSON number only: json.Number alone would also take a numeric string.
	dec := json.NewDecoder(bytes.NewReader(obj["status"]))
	dec.UseNumber()
	var status any
	if err := dec.Decode(&status); err != nil {
		return errors.New("status must be an integer")
	}
	num, isNumber := status.(json.Number)
	if !isNumber {
		return errors.New("status must be an integer")
	}
	if n, err := num.Int64(); err != nil || (n != 0 && (n < 100 || n > 599)) {
		return fmt.Errorf("status %s must be 0 or an HTTP status", num)
	}
	if _, ok := jsonString(obj["code"]); !ok {
		return errors.New("code must be a string")
	}
	return nil
}

// ---------------------------------------------------------------------------
// Engine
// ---------------------------------------------------------------------------

// runStartupPairCases runs every pair case with the two commands and reports
// each one. It returns an error naming the cases that failed.
func runStartupPairCases(suite *StartupSuite, providerCmd, callerCmd string, wait time.Duration) error {
	provider := strings.Fields(providerCmd)
	caller := strings.Fields(callerCmd)
	if len(provider) == 0 || len(caller) == 0 {
		return errors.New("empty --startup-provider-cmd or --startup-caller-cmd")
	}
	if len(suite.Pair) == 0 {
		return errors.New(`pair mode needs pair cases: the start-up vectors have no "pair" section`)
	}
	var failed []string
	for _, pc := range suite.Pair {
		if err := runPairCase(provider, caller, pc, wait); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [startup pair %s]: %v\n", pc.ID, err)
			failed = append(failed, pc.ID)
		} else {
			fmt.Printf("PASS [startup pair %s]\n", pc.ID)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d start-up pair case(s) failed: %s", len(failed), strings.Join(failed, ", "))
	}
	return nil
}

// lineLog collects a child's stdout lines.
type lineLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *lineLog) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
}

func (l *lineLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

func runPairCase(providerCmd, callerCmd []string, pc PairCase, wait time.Duration) (err error) {
	// The relay binds first and holds its port while the provider's is
	// chosen, so the two never coincide.
	relayLn, err := listenLoopback()
	if err != nil {
		return err
	}
	ports, release, err := allocatePorts("{port}")
	if err != nil {
		_ = relayLn.Close()
		return err
	}
	// Deferred first, so it runs after both children have been stopped.
	defer release()
	providerURL := "http://127.0.0.1:" + ports["{port}"]
	proxy := peer.NewRecordingProxy(providerURL)
	relay := &httptest.Server{Listener: relayLn, Config: &http.Server{Handler: proxy}}
	relay.Start()
	defer relay.Close()
	ports["{peer}"] = fmt.Sprint(relayLn.Addr().(*net.TCPAddr).Port)
	subst := portSubstituter(ports)

	providerOut := &lineLog{}
	announced := newAnnouncement()
	provider, err := startChild(providerCmd, childEnv(pc.Provider.Settings, subst), wait, false, func(line string) {
		providerOut.add(line)
		announced.line(line)
	})
	if err != nil {
		return fmt.Errorf("provider: %w", err)
	}
	var caller *startupChild
	callerOut := &lineLog{}
	// Both children go on every path, and a failure carries what they wrote.
	defer func() {
		if caller != nil {
			caller.stop()
		}
		provider.stop()
		if err != nil {
			if caller != nil {
				err = fmt.Errorf("%w\ncaller stdout:\n%s\ncaller stderr:\n%s", err,
					strings.Join(callerOut.all(), "\n"), caller.stderr.String())
			}
			err = fmt.Errorf("%w\nprovider stdout:\n%s\nprovider stderr:\n%s", err,
				strings.Join(providerOut.all(), "\n"), provider.stderr.String())
		}
	}()

	// Nothing connects to the provider's port before the provider has
	// announced that it holds it (listening.go). A provider that exits fails
	// the case at once, not at the deadline.
	deadline := time.Now().Add(wait)
	assigned, _ := strconv.Atoi(ports["{port}"])
	if err := announced.wait("provider", assigned, deadline, provider.exited, provider.status); err != nil {
		return err
	}
	if herr := waitHealthyUnless(providerURL, time.Until(deadline), provider.exited); herr != nil {
		select {
		case <-provider.exited:
			return fmt.Errorf("provider exited with status %d before it was healthy", provider.exitCode)
		default:
			return fmt.Errorf("provider: %w", herr)
		}
	}

	caller, err = startChild(callerCmd, childEnv(pc.Caller.Settings, subst), wait, false, callerOut.add)
	if err != nil {
		return fmt.Errorf("caller: %w", err)
	}
	select {
	case <-caller.exited:
	case <-time.After(wait):
		return fmt.Errorf("caller did not exit within %s", wait)
	}
	got, err := checkCallerLine(caller, callerOut.all())
	if err != nil {
		return err
	}
	// What the relay saw comes before what the caller made of it: a wrong
	// request explains a wrong report.
	if err := checkRelayed(proxy.Exchanges(), pc.Expect.Observed); err != nil {
		return err
	}
	if err := checkReported(got, pc.Expect.Reported); err != nil {
		return err
	}
	return stillRunning("provider", provider.exited, provider.status)
}

// checkCallerLine checks that the caller exited 0 having written exactly one
// line, and returns that line strictly decoded. Blank lines are skipped, as in
// process mode.
func checkCallerLine(caller *startupChild, written []string) (map[string]json.RawMessage, error) {
	if caller.exitCode != 0 {
		return nil, fmt.Errorf("caller exit status: expected 0, got %d", caller.exitCode)
	}
	if caller.stdoutErr != nil {
		return nil, fmt.Errorf("caller stdout: %w", caller.stdoutErr)
	}
	var lines []string
	for _, line := range written {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) != 1 {
		return nil, fmt.Errorf("caller wrote %d lines, expected exactly one", len(lines))
	}
	got, err := decodeCallerLine(lines[0])
	if err != nil {
		return nil, fmt.Errorf("caller line %q: %w", lines[0], err)
	}
	return got, nil
}

// checkReported checks that every key the case gives equals the caller's.
func checkReported(got, want map[string]json.RawMessage) error {
	// The outcome first, so a different outcome is named as such.
	keys := make([]string, 0, len(want))
	for key := range want {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if (keys[i] == "outcome") != (keys[j] == "outcome") {
			return keys[i] == "outcome"
		}
		return keys[i] < keys[j]
	})
	for _, key := range keys {
		if !jsonEqual(want[key], got[key]) {
			return fmt.Errorf("reported %s: expected %s, caller wrote %s", key, want[key], got[key])
		}
	}
	return nil
}

// decodeCallerLine strictly decodes a caller's line: wire-v2.md §7's outcome
// vocabulary without id.
func decodeCallerLine(line string) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(strings.NewReader(line))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return nil, errors.New("not JSON")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("trailing data after the JSON value")
	}
	if err := wire.ValidateValueJSON(raw); err != nil {
		return nil, err
	}
	var head struct {
		Outcome *string `json:"outcome"`
	}
	if err := json.Unmarshal(raw, &head); err != nil || head.Outcome == nil {
		return nil, errors.New("not an object with a string outcome")
	}
	switch *head.Outcome {
	case "ok":
		return strictObject(raw, []string{"outcome", "result"}, nil)
	case "error":
		obj, err := strictObject(raw, []string{"outcome", "category", "status", "code", "message"}, nil)
		if err != nil {
			return nil, err
		}
		if err := validateErrorFields(obj); err != nil {
			return nil, err
		}
		if _, ok := jsonString(obj["message"]); !ok {
			return nil, errors.New("message must be a string")
		}
		return obj, nil
	default:
		return nil, fmt.Errorf("unknown outcome %q", *head.Outcome)
	}
}

// checkRelayed checks that the relay saw exactly the one call, with exactly the
// expected Authorization field, answered with the expected status and one whole
// answer of the kind that status has.
func checkRelayed(exchanges []peer.RecordedExchange, want PairObserved) error {
	if len(exchanges) != 1 {
		return fmt.Errorf("the relay saw %d RPC request(s), expected exactly one", len(exchanges))
	}
	ex := exchanges[0]
	req := ex.Request
	if req.Method != http.MethodPost || req.Path != pairCallPath {
		return fmt.Errorf("relayed request: expected POST %s, got %s %s", pairCallPath, req.Method, req.Path)
	}
	auth, present := req.Headers[wire.HeaderAuthorization]
	switch {
	case want.Authorization == nil && present:
		return fmt.Errorf("relayed Authorization: expected no field, got %q", auth)
	case want.Authorization != nil && (len(auth) != 1 || auth[0] != *want.Authorization):
		return fmt.Errorf("relayed Authorization: expected %q, got %q", *want.Authorization, auth)
	}
	args, err := wire.DecodeEnvelopeArgs(req.RawBody)
	if err != nil {
		return fmt.Errorf("relayed body %q: %w", req.RawBody, err)
	}
	if len(args) != 1 || !jsonEqual(args["text"], json.RawMessage(`"`+pairCallText+`"`)) {
		return fmt.Errorf("relayed args: expected {\"text\":%q}, got %s", pairCallText, bytes.TrimSpace(req.RawBody))
	}
	if ex.ResponseStatus != want.Status {
		return fmt.Errorf("relayed response status: expected %d, got %d (%s)", want.Status, ex.ResponseStatus, ex.ResponseBody)
	}
	answer := httpAnswer{status: ex.ResponseStatus, header: ex.ResponseHeaders, body: ex.ResponseBody}
	if answer.status != http.StatusOK {
		if _, err := answer.checkError(); err != nil {
			return fmt.Errorf("relayed response: %w", err)
		}
		return nil
	}
	result, err := answer.checkSuccess()
	if err == nil && !jsonEqual(result, json.RawMessage(`"`+pairCallText+`"`)) {
		err = answer.fault(fmt.Errorf("the result must be %q", pairCallText))
	}
	if err != nil {
		return fmt.Errorf("relayed response: %w", err)
	}
	return nil
}

package main

// The described start-up process mode: --startup-cmd with --description sends
// the provider's identity for the interface Conformance and nothing else.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const describedIdentity = "Conformance@1.2.0"

// TestMain lets a test run the runner's own main in a child process, to see
// its exit status and whether it started a fixture.
func TestMain(m *testing.M) {
	if os.Getenv("CARAVAN_RUNNER_MAIN") == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// describedCase serves Conformance under fixtureIface (empty: the bare name),
// records each request in the returned log, and exercises the interface of
// the ping, the held call, and another interface.
func describedCase(t *testing.T, fixtureIface string) (ProcessCase, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "requests")
	return ProcessCase{
		ID: "described", Entry: "serve",
		Settings: map[string]string{"PORT": "{port}", "FAKE_IFACE": fixtureIface, "FAKE_LOG": log},
		Steps: []Step{
			{Control: "release-ready"},
			{Observe: "health", Status: 200},
			{Observe: "rpc", Token: strp("t"), Status: 200},
			{Observe: "rpc", Interface: "Other", Token: strp("t"), Status: 200},
			{Call: "held", Token: strp("t")},
			{Signal: "SIGTERM"},
			{Control: "release-held"},
			{Observe: "held-call", Status: 200},
		},
		Expect: ProcessExpect{Exit: intp(0), MainEntered: boolp(false), Bound: strp("{port}")},
	}, log
}

// requestsOf reads the log as "<path interface> <header>" lines.
func requestsOf(t *testing.T, log string) []string {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func TestStartupDescribedSendsIdentityForConformance(t *testing.T) {
	pc, log := describedCase(t, describedIdentity)
	if err := runProcessCaseAs(helperCmd(), pc, 5*time.Second, describedIdentity); err != nil {
		t.Fatal(err)
	}
	var conformance, other int
	for _, line := range requestsOf(t, log) {
		switch line {
		case "Conformance " + describedIdentity:
			conformance++ // the path keeps the bare name
		case "Other Other":
			other++
		default:
			t.Errorf("unexpected request %q", line)
		}
	}
	// The ping and the held call.
	if conformance < 2 || other < 1 {
		t.Errorf("saw %d Conformance and %d Other requests", conformance, other)
	}
}

func TestStartupBareSendsBareName(t *testing.T) {
	pc, log := describedCase(t, "")
	if err := runProcessCase(helperCmd(), pc, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	for _, line := range requestsOf(t, log) {
		if f := strings.Fields(line); f[0] != f[1] {
			t.Errorf("request %q is not bare", line)
		}
	}
}

// A provider that refuses the identity (another major, or only the bare name)
// fails the run, and the runner does not try the bare name.
func TestStartupDescribedRefusedIdentityFailsWithoutBareRetry(t *testing.T) {
	for name, fixtureIface := range map[string]string{
		"another major":  "Conformance@2.0.0",
		"bare name only": "Conformance",
	} {
		t.Run(name, func(t *testing.T) {
			pc, log := describedCase(t, fixtureIface)
			if err := runProcessCaseAs(helperCmd(), pc, 500*time.Millisecond, describedIdentity); err == nil {
				t.Fatal("the run passed")
			}
			for _, line := range requestsOf(t, log) {
				if line == "Conformance Conformance" {
					t.Errorf("a request carried the bare name: %q", line)
				}
			}
		})
	}
}

// runnerMain runs the runner's main with args and returns its exit status.
func runnerMain(t *testing.T, args ...string) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "CARAVAN_RUNNER_MAIN=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	t.Fatalf("%v\n%s", err, out)
	return -1
}

func TestStartupDescriptionFileIsCheckedBeforeAnyChild(t *testing.T) {
	dir := t.TempDir()
	malformed := filepath.Join(dir, "malformed.json")
	if err := os.WriteFile(malformed, []byte(`{"format":`), 0o600); err != nil {
		t.Fatal(err)
	}
	// The valid description, renamed: a description of another interface.
	good, err := os.ReadFile("../testdata/descriptions/conformance-1.2.0.interface.json")
	if err != nil {
		t.Fatal(err)
	}
	renamed := strings.Replace(string(good), `"name": "Conformance"`, `"name": "Comments"`, 1)
	if renamed == string(good) {
		t.Fatal("the description's name did not change")
	}
	other := filepath.Join(dir, "other.json")
	if err := os.WriteFile(other, []byte(renamed), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"missing":         filepath.Join(dir, "absent.json"),
		"malformed":       malformed,
		"other interface": other,
	} {
		t.Run(name, func(t *testing.T) {
			marker := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".started")
			status := runnerMain(t,
				"--startup-vectors", "../vectors/startup.json",
				"--startup-cmd", strings.Join(helperCmd(), " ")+" --touch-file "+marker,
				"--description", path)
			if status != 1 {
				t.Errorf("exit status %d, want 1", status)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Error("a child was started")
			}
		})
	}
	// The control: with the published description the same command starts its
	// fixture, so the mark is one a started child leaves.
	marker := filepath.Join(dir, "control.started")
	runnerMain(t,
		"--startup-vectors", "../vectors/startup.json", "--startup-wait", "100ms",
		"--startup-cmd", strings.Join(helperCmd(), " ")+" --touch-file "+marker,
		"--description", "../testdata/descriptions/conformance-1.2.0.interface.json")
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("a started child left no mark: %v", err)
	}
}

func TestStartupPairAloneWithDescriptionIsUsageError(t *testing.T) {
	status := runnerMain(t,
		"--startup-vectors", "../vectors/startup.json",
		"--startup-provider-cmd", "unused", "--startup-caller-cmd", "unused",
		"--description", "../testdata/descriptions/conformance-1.2.0.interface.json")
	if status != 2 {
		t.Errorf("exit status %d, want 2", status)
	}
}

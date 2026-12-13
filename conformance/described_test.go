package conformance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
	"github.com/paulxiep/caravan/conformance/wire/description"
)

// The described run: the Go peer and the helper providers take their identity
// from a description file; the independent driver and the helper caller built
// from a description speak for one.

const descriptionsDir = "testdata/descriptions"

func fixture(version string) string {
	return filepath.Join(descriptionsDir, "conformance-"+version+".interface.json")
}

// helperDescription is the description a helper provider or caller is started
// with, from CARAVAN_CONFORMANCE_HELPER_DESCRIPTION; none means bare.
func helperDescription() (*description.Description, error) {
	path := os.Getenv("CARAVAN_CONFORMANCE_HELPER_DESCRIPTION")
	if path == "" {
		return nil, nil
	}
	return peer.LoadDescription(path)
}

func runDescribedHelperMode(mode string, args []string) (int, bool) {
	switch mode {
	case "driver-described":
		return runHelperDescribedCaller(args, false), true
	case "driver-described-wrong-declared":
		return runHelperDescribedCaller(args, true), true
	}
	return 0, false
}

// runHelperDescribedCaller is a caller built from its description, as small
// as the described cases need: it sends its identity, decodes each result by
// the method's result type (a value that does not decode is a transport error,
// status 200), and reports on each remote error whether it is the declared
// error of wire/interface.md §6 or the generic remote error.
func runHelperDescribedCaller(args []string, flipDeclared bool) int {
	fs := flag.NewFlagSet("driver", flag.ContinueOnError)
	targetURL := fs.String("target-url", "", "")
	vectorsPath := fs.String("vectors", "", "")
	skipFaults := fs.Bool("skip-faults", false, "")
	skipForward := fs.Bool("skip-forward", false, "")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	desc, err := helperDescription()
	if err != nil || desc == nil {
		fmt.Fprintf(os.Stderr, "described caller needs a description: %v\n", err)
		return 2
	}
	suite, err := peer.LoadVectorSuite(*vectorsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load vectors: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(os.Stdout)
	for _, v := range suite.Vectors {
		if v.Kind != "call" || (*skipFaults && v.PeerFault != nil) || (*skipForward && v.RequiresForwardPeer) {
			continue
		}
		token := suite.SharedToken
		if v.Token != nil {
			token = *v.Token
		}
		timeout := wire.DefaultClientTimeout
		if v.TimeoutMS > 0 {
			timeout = time.Duration(v.TimeoutMS) * time.Millisecond
		}
		client := wire.NewClient(wire.ClientConfig{BaseURL: *targetURL, Token: token, Timeout: timeout})
		ctx := context.Background()
		if v.Trace != nil {
			ctx = wire.WithTraceContext(ctx, *v.Trace)
		}
		callArgs := map[string]any{}
		omit := map[string]bool{}
		for _, k := range v.OmitArgs {
			omit[k] = true
		}
		for k, val := range v.Args {
			if !omit[k] {
				callArgs[k] = val
			}
		}
		var res json.RawMessage
		err := client.Call(ctx, peer.InterfaceName, desc.Identity(), v.Method, callArgs, &res)
		method, _ := desc.Method(v.Method)
		var out peer.DriverOutcome
		var rem *wire.RemoteError
		switch {
		case err == nil:
			out = peer.DriverOutcome{ID: v.ID, Outcome: "ok", Result: res}
			want := description.Type{}
			if method.Result != nil {
				want = *method.Result
			}
			if (method.Result == nil && !bytes.Equal(bytes.TrimSpace(res), []byte("null"))) ||
				(method.Result != nil && !valueMatches(desc, want, res)) {
				out = peer.DriverOutcome{ID: v.ID, Outcome: "error", Category: "transport", Status: http.StatusOK, Message: "result does not decode as " + v.Method + "'s result type"}
			}
		case errors.As(err, &rem):
			out = driverOutcomeFromWireError(v.ID, err)
			declared := isDeclared(desc, method, rem)
			if flipDeclared {
				declared = !declared
			}
			out.Declared = &declared
		default:
			out = driverOutcomeFromWireError(v.ID, err)
		}
		if err := enc.Encode(out); err != nil {
			return 1
		}
	}
	return 0
}

// isDeclared is wire/interface.md §6: the code is declared and listed by the
// method, and its details are absent when it declares no details type, or
// present and decoding when it declares one.
func isDeclared(d *description.Description, m description.Method, rem *wire.RemoteError) bool {
	listed := false
	for _, name := range m.Errors {
		listed = listed || name == rem.Code
	}
	decl, ok := d.Error(rem.Code)
	if !listed || !ok {
		return false
	}
	absent := len(bytes.TrimSpace(rem.Details)) == 0 || bytes.Equal(bytes.TrimSpace(rem.Details), []byte("null"))
	if decl.Details == nil {
		return absent
	}
	return !absent && valueMatches(d, *decl.Details, rem.Details)
}

// valueMatches reports whether raw is a value of t (wire-v2.md §3,
// wire/interface.md §4-§5): closed structs, required fields present, omittable
// fields absent or null.
func valueMatches(d *description.Description, t description.Type, raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return t.Nullable
	}
	switch t.Kind {
	case description.Boolean:
		return bytes.Equal(trimmed, []byte("true")) || bytes.Equal(trimmed, []byte("false"))
	case description.Integer:
		_, err := wire.ParseSafeInt(trimmed)
		return err == nil
	case description.Number:
		_, err := wire.ParseFiniteFloat(trimmed)
		return err == nil
	case description.String:
		var s string
		return json.Unmarshal(trimmed, &s) == nil
	case description.Bytes:
		var b wire.Bytes
		return json.Unmarshal(trimmed, &b) == nil
	case description.List:
		var elems []json.RawMessage
		if json.Unmarshal(trimmed, &elems) != nil || elems == nil {
			return false
		}
		for _, e := range elems {
			if !valueMatches(d, *t.Elem, e) {
				return false
			}
		}
		return true
	case description.Map:
		var vals map[string]json.RawMessage
		if json.Unmarshal(trimmed, &vals) != nil || vals == nil {
			return false
		}
		for _, e := range vals {
			if !valueMatches(d, *t.Elem, e) {
				return false
			}
		}
		return true
	case description.Ref:
		named, ok := d.Type(t.Ref)
		if !ok {
			return false
		}
		if named.Kind == description.Enum {
			var s string
			if json.Unmarshal(trimmed, &s) != nil {
				return false
			}
			for _, v := range named.Values {
				if v == s {
					return true
				}
			}
			return false
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(trimmed, &fields) != nil || fields == nil {
			return false
		}
		known := map[string]bool{}
		for _, f := range named.Fields {
			known[f.Name] = true
			v, present := fields[f.Name]
			if !present {
				if f.Required {
					return false
				}
				continue
			}
			if !valueMatches(d, f.Type, v) {
				return false
			}
		}
		for k := range fields {
			if !known[k] {
				return false
			}
		}
		return true
	}
	return false
}

// wrongIdentityFixture writes the 1.2.0 fixture with version 1.2.1: every
// header the 1.2.0 provider serves or refuses is served or refused the same
// way, so only the identity it names differs.
func wrongIdentityFixture(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(fixture("1.2.0"))
	if err != nil {
		t.Fatal(err)
	}
	wrong := bytes.Replace(raw, []byte(`"version": "1.2.0"`), []byte(`"version": "1.2.1"`), 1)
	if _, err := description.Read(wrong); err != nil {
		t.Fatalf("wrong-identity fixture is not a valid description: %v", err)
	}
	path := filepath.Join(t.TempDir(), "conformance-1.2.1.interface.json")
	if err := os.WriteFile(path, wrong, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func runRunner(t *testing.T, runnerBin string, env []string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(runnerBin, append([]string{"--vectors", "vectors/wire-v2.json", "--versions", "vectors/versions.json"}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestDescribedRunPasses(t *testing.T) {
	runnerBin, driverBin := buildRunnerAndDriver(t)
	selfBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	provider := fixture("1.2.0")
	described := func(caller string) []string {
		return []string{"--description", provider, "--caller-description", fixture(caller)}
	}

	t.Run("self-test", func(t *testing.T) {
		if out, err := runRunner(t, runnerBin, nil, "--description", provider, "--self-test"); err != nil {
			t.Fatalf("described self-test failed: %v\n%s", err, out)
		}
	})
	t.Run("server-cmd", func(t *testing.T) {
		env := []string{"CARAVAN_CONFORMANCE_HELPER_MODE=real-server", "CARAVAN_CONFORMANCE_HELPER_DESCRIPTION=" + provider}
		if out, err := runRunner(t, runnerBin, env, "--description", provider, "--server-cmd", selfBin); err != nil {
			t.Fatalf("described --server-cmd failed: %v\n%s", err, out)
		}
	})
	t.Run("bare-converse", func(t *testing.T) {
		if out, err := runRunner(t, runnerBin, nil, "--self-test"); err != nil {
			t.Fatalf("bare self-test with versions failed: %v\n%s", err, out)
		}
		env := []string{"CARAVAN_CONFORMANCE_HELPER_MODE=real-server"}
		if out, err := runRunner(t, runnerBin, env, "--server-cmd", selfBin); err != nil {
			t.Fatalf("bare --server-cmd with versions failed: %v\n%s", err, out)
		}
	})
	for _, caller := range []string{"1.2.0", "1.1.0", "1.3.0"} {
		t.Run("client-cmd-independent-"+caller, func(t *testing.T) {
			driver := driverBin + " --description " + fixture(caller)
			if out, err := runRunner(t, runnerBin, nil, append(described(caller), "--client-cmd", driver)...); err != nil {
				t.Fatalf("independent driver as %s failed: %v\n%s", caller, err, out)
			}
		})
		t.Run("client-cmd-typed-"+caller, func(t *testing.T) {
			env := []string{"CARAVAN_CONFORMANCE_HELPER_MODE=driver-described", "CARAVAN_CONFORMANCE_HELPER_DESCRIPTION=" + fixture(caller)}
			if out, err := runRunner(t, runnerBin, env, append(described(caller), "--typed-caller", "--client-cmd", selfBin)...); err != nil {
				t.Fatalf("described caller as %s failed: %v\n%s", caller, err, out)
			}
		})
		t.Run("pair-"+caller, func(t *testing.T) {
			env := []string{"CARAVAN_CONFORMANCE_HELPER_MODE=real-server", "CARAVAN_CONFORMANCE_HELPER_DESCRIPTION=" + provider}
			pair := fmt.Sprintf("ind:%s --description %s=go:%s", driverBin, fixture(caller), selfBin)
			if out, err := runRunner(t, runnerBin, env, append(described(caller), "--pair", pair)...); err != nil {
				t.Fatalf("described pair as %s failed: %v\n%s", caller, err, out)
			}
		})
	}
}

// TestDescribedRunCatchesWrongIdentity: each run must fail, for the reason named.
func TestDescribedRunCatchesWrongIdentity(t *testing.T) {
	runnerBin, driverBin := buildRunnerAndDriver(t)
	selfBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	provider := fixture("1.2.0")
	wrong := wrongIdentityFixture(t)

	for _, tc := range []struct {
		name, want string
		env        []string
		args       []string
	}{
		{
			name: "self-test-peer-with-wrong-identity",
			want: "names the provider identity Conformance@1.2.0 0 time(s)",
			args: []string{"--description", provider, "--peer-description", wrong, "--self-test"},
		},
		{
			name: "server-cmd-provider-with-wrong-identity",
			want: "names the provider identity Conformance@1.2.0 0 time(s)",
			env:  []string{"CARAVAN_CONFORMANCE_HELPER_MODE=real-server", "CARAVAN_CONFORMANCE_HELPER_DESCRIPTION=" + wrong},
			args: []string{"--description", provider, "--server-cmd", selfBin},
		},
		{
			name: "client-cmd-wrong-onward-identity",
			want: "downstream expected X-Caravan-Rpc-Interface=Conformance@1.2.0",
			args: []string{"--description", provider, "--peer-description", wrong, "--client-cmd", driverBin + " --description " + provider},
		},
		{
			name: "server-cmd-bare-provider-in-described-run",
			want: "interface-mismatch",
			env:  []string{"CARAVAN_CONFORMANCE_HELPER_MODE=real-server"},
			args: []string{"--description", provider, "--server-cmd", selfBin},
		},
		{
			name: "client-cmd-caller-sends-another-version",
			want: "expected X-Caravan-Rpc-Interface=Conformance@1.1.0",
			args: []string{"--description", provider, "--caller-description", fixture("1.1.0"), "--client-cmd", driverBin + " --description " + provider},
		},
		{
			name: "client-cmd-caller-sends-bare-name",
			want: "interface-mismatch",
			args: []string{"--description", provider, "--client-cmd", driverBin},
		},
		{
			name: "typed-caller-reports-wrong-declared",
			want: "expected declared=",
			env:  []string{"CARAVAN_CONFORMANCE_HELPER_MODE=driver-described-wrong-declared", "CARAVAN_CONFORMANCE_HELPER_DESCRIPTION=" + provider},
			args: []string{"--description", provider, "--typed-caller", "--client-cmd", selfBin},
		},
		{
			name: "typed-caller-without-declared",
			want: "the outcome line has none",
			args: []string{"--description", provider, "--typed-caller", "--client-cmd", driverBin + " --description " + provider},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runRunner(t, runnerBin, tc.env, tc.args...)
			if err == nil {
				t.Fatalf("expected the runner to fail, got PASS:\n%s", out)
			}
			if !strings.Contains(out, tc.want) {
				t.Fatalf("expected failure mentioning %q, got:\n%s", tc.want, out)
			}
		})
	}
}

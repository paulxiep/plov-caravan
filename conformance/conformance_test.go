package conformance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("CARAVAN_CONFORMANCE_HELPER_MODE"); mode != "" {
		os.Exit(runHelperMode(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func runHelperMode(mode string, args []string) int {
	switch mode {
	case "real-server":
		return runHelperRealServer()
	case "fake-noforward-server":
		return runHelperFakeNoForwardServer()
	case "driver-send-omitted-args":
		return runHelperBrokenDriver(args, true, false)
	case "driver-wrong-content-type":
		return runHelperBrokenDriver(args, false, true)
	case "driver-stdout-only":
		return runHelperStdoutOnlyDriver(args)
	case "pair-stdout-only-vs-real-server":
		if len(args) > 0 {
			return runHelperStdoutOnlyDriver(args)
		}
		return runHelperRealServer()
	case "pair-lying-driver-vs-wrong-result-server":
		if len(args) > 0 {
			return runHelperBrokenDriver(args, false, false)
		}
		return runHelperWrongPingServer(false)
	case "pair-lying-driver-vs-500-server":
		if len(args) > 0 {
			return runHelperBrokenDriver(args, false, false)
		}
		return runHelperWrongPingServer(true)
	case "server-wrong-downstream-text":
		return runHelperWrongDownstreamTextServer()
	case "driver-retry-once":
		return runHelperRetryOnceDriver(args)
	case "server-slow-health":
		return runHelperSlowHealthServer()
	case "driver-3x-timeout":
		return runHelperCustomDriver(args, 3, "")
	case "pair-3x-timeout-vs-real-server":
		if len(args) > 0 {
			return runHelperCustomDriver(args, 3, "")
		}
		return runHelperRealServer()
	case "driver-emit-populated-details":
		return runHelperCustomDriver(args, 1, `{"extra":true}`)
	case "driver-emit-null-details":
		return runHelperCustomDriver(args, 1, `null`)
	case "pair-lying-driver-vs-unexpected-details-server":
		if len(args) > 0 {
			return runHelperBrokenDriver(args, false, false)
		}
		return runHelperUnexpectedDetailsServer()
	default:
		if code, ok := runDescribedHelperMode(mode, args); ok {
			return code
		}
		fmt.Fprintf(os.Stderr, "unknown helper mode %q\n", mode)
		return 2
	}
}

func runHelperRealServer() int {
	addr := os.Getenv("CARAVAN_RPC_BIND_ADDR")
	token := os.Getenv("CARAVAN_RPC_SHARED_SECRET")
	maxBytes, _ := strconv.ParseInt(os.Getenv("CARAVAN_RPC_MAX_BODY_BYTES"), 10, 64)
	downstreamURL := os.Getenv("CARAVAN_CONFORMANCE_DOWNSTREAM_URL")
	var downstream *wire.Client
	if downstreamURL != "" {
		downstream = wire.NewClient(wire.ClientConfig{
			BaseURL: downstreamURL,
			Token:   token,
		})
	}
	// A described helper provider takes its identity from the file named here.
	desc, err := helperDescription()
	if err != nil {
		fmt.Fprintf(os.Stderr, "load description: %v\n", err)
		return 1
	}
	srv, err := peer.NewDescribedConformanceServer(wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  token,
		MaxBodyBytes: maxBytes,
	}, downstream, desc)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create server: %v\n", err)
		return 1
	}
	if err := serveAnnounced(addr, srv); err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		return 1
	}
	return 0
}

func runHelperFakeNoForwardServer() int {
	addr := os.Getenv("CARAVAN_RPC_BIND_ADDR")
	token := os.Getenv("CARAVAN_RPC_SHARED_SECRET")
	maxBytes, _ := strconv.ParseInt(os.Getenv("CARAVAN_RPC_MAX_BODY_BYTES"), 10, 64)
	srv, err := peer.NewConformanceServer(wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  token,
		MaxBodyBytes: maxBytes,
	}, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create server: %v\n", err)
		return 1
	}
	// Intercept echo_trace with forward:true and fabricate a response without calling downstream.
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == wire.PathPrefix+peer.InterfaceName+"/echo_trace" {
			var body struct {
				Args struct {
					Forward bool   `json:"forward"`
					Text    string `json:"text"`
				} `json:"args"`
			}
			raw := new(bytes.Buffer)
			_, _ = raw.ReadFrom(r.Body)
			if err := json.Unmarshal(raw.Bytes(), &body); err == nil && body.Args.Forward {
				tp := r.Header.Get(wire.HeaderTraceparent)
				ts := r.Header.Get(wire.HeaderTracestate)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set(wire.HeaderWireVersion, wire.Version)
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"result": peer.TraceReport{
						Traceparent: tp,
						Tracestate:  ts,
						Forwarded: &peer.ForwardedTrace{
							Traceparent: tp,
							Tracestate:  ts,
							Text:        body.Args.Text,
						},
					},
				})
				return
			}
			r.Body = http.MaxBytesReader(w, http.NoBody, 0)
			r.Body = &bytesReadCloser{Reader: bytes.NewReader(raw.Bytes())}
		}
		srv.ServeHTTP(w, r)
	})
	if err := serveAnnounced(addr, h); err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		return 1
	}
	return 0
}

type bytesReadCloser struct {
	*bytes.Reader
}

func (b *bytesReadCloser) Close() error { return nil }

func runHelperWrongPingServer(return500 bool) int {
	addr := os.Getenv("CARAVAN_RPC_BIND_ADDR")
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(wire.HeaderWireVersion, wire.Version)
		if r.URL.Path == wire.HealthPath {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		if return500 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"internal","message":"boom"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"result":"not-null"}`))
	})
	if err := serveAnnounced(addr, h); err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		return 1
	}
	return 0
}

func runHelperWrongDownstreamTextServer() int {
	addr := os.Getenv("CARAVAN_RPC_BIND_ADDR")
	token := os.Getenv("CARAVAN_RPC_SHARED_SECRET")
	maxBytes, _ := strconv.ParseInt(os.Getenv("CARAVAN_RPC_MAX_BODY_BYTES"), 10, 64)
	downstreamURL := os.Getenv("CARAVAN_CONFORMANCE_DOWNSTREAM_URL")
	downstream := wire.NewClient(wire.ClientConfig{
		BaseURL: downstreamURL,
		Token:   token,
	})
	srv, err := peer.NewConformanceServer(wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  token,
		MaxBodyBytes: maxBytes,
	}, downstream)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create server: %v\n", err)
		return 1
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == wire.PathPrefix+peer.InterfaceName+"/echo_trace" {
			var body struct {
				Args struct {
					Forward bool   `json:"forward"`
					Text    string `json:"text"`
				} `json:"args"`
			}
			raw := new(bytes.Buffer)
			_, _ = raw.ReadFrom(r.Body)
			if err := json.Unmarshal(raw.Bytes(), &body); err == nil && body.Args.Forward {
				tp := r.Header.Get(wire.HeaderTraceparent)
				ts := r.Header.Get(wire.HeaderTracestate)
				ctx := wire.WithTraceContext(context.Background(), wire.TraceContext{
					Traceparent: tp,
					Tracestate:  ts,
				})
				var sub peer.TraceReport
				if err := downstream.Call(ctx, peer.InterfaceName, peer.InterfaceName, "echo_trace", map[string]any{
					"forward": false,
					"text":    "wrong-downstream-text",
				}, &sub); err != nil {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set(wire.HeaderWireVersion, wire.Version)
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"internal","message":"downstream failed"}}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set(wire.HeaderWireVersion, wire.Version)
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"result": peer.TraceReport{
						Traceparent: tp,
						Tracestate:  ts,
						Forwarded: &peer.ForwardedTrace{
							Traceparent: sub.Traceparent,
							Tracestate:  sub.Tracestate,
							Text:        body.Args.Text,
						},
					},
				})
				return
			}
			r.Body = &bytesReadCloser{Reader: bytes.NewReader(raw.Bytes())}
		}
		srv.ServeHTTP(w, r)
	})
	if err := serveAnnounced(addr, h); err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		return 1
	}
	return 0
}

func runHelperRetryOnceDriver(args []string) int {
	fs := flag.NewFlagSet("driver", flag.ContinueOnError)
	targetURL := fs.String("target-url", "", "")
	vectorsPath := fs.String("vectors", "", "")
	skipFaults := fs.Bool("skip-faults", false, "")
	skipForward := fs.Bool("skip-forward", false, "")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	suite, err := peer.LoadVectorSuite(*vectorsPath)
	if err != nil {
		return 1
	}
	enc := json.NewEncoder(os.Stdout)
	retried := false
	for _, v := range suite.Vectors {
		if v.Kind != "call" {
			continue
		}
		if *skipFaults && v.PeerFault != nil {
			continue
		}
		if *skipForward && v.RequiresForwardPeer {
			continue
		}
		client := wire.NewClient(wire.ClientConfig{
			BaseURL: *targetURL,
			Token:   suite.SharedToken,
		})
		callArgs := make(map[string]any, len(v.Args))
		for k, val := range v.Args {
			callArgs[k] = val
		}
		var res json.RawMessage
		_ = client.Call(context.Background(), peer.InterfaceName, peer.InterfaceName, v.Method, callArgs, &res)
		if !retried {
			retried = true
			_ = client.Call(context.Background(), peer.InterfaceName, peer.InterfaceName, v.Method, callArgs, &res)
		}
		_ = enc.Encode(peer.DriverOutcome{ID: v.ID, Outcome: "ok", Result: res})
	}
	return 0
}

func runHelperSlowHealthServer() int {
	addr := os.Getenv("CARAVAN_RPC_BIND_ADDR")
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(wire.HeaderWireVersion, wire.Version)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	if err := serveAnnounced(addr, h); err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		return 1
	}
	return 0
}

func runHelperUnexpectedDetailsServer() int {
	addr := os.Getenv("CARAVAN_RPC_BIND_ADDR")
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(wire.HeaderWireVersion, wire.Version)
		if r.URL.Path == wire.HealthPath {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"CardDeclined","message":"insufficient funds","details":{"extra":true}}}`))
	})
	if err := serveAnnounced(addr, h); err != nil {
		fmt.Fprintf(os.Stderr, "listen: %v\n", err)
		return 1
	}
	return 0
}

func runHelperCustomDriver(args []string, timeoutMult int, overrideDetails string) int {
	fs := flag.NewFlagSet("driver", flag.ContinueOnError)
	targetURL := fs.String("target-url", "", "")
	vectorsPath := fs.String("vectors", "", "")
	skipFaults := fs.Bool("skip-faults", false, "")
	skipForward := fs.Bool("skip-forward", false, "")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	suite, err := peer.LoadVectorSuite(*vectorsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load vectors: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(os.Stdout)
	for _, v := range suite.Vectors {
		if v.Kind != "call" {
			continue
		}
		if *skipFaults && v.PeerFault != nil {
			continue
		}
		if *skipForward && v.RequiresForwardPeer {
			continue
		}
		token := suite.SharedToken
		if v.Token != nil {
			token = *v.Token
		}
		timeout := wire.DefaultClientTimeout
		if v.TimeoutMS > 0 {
			timeout = time.Duration(v.TimeoutMS*timeoutMult) * time.Millisecond
		}
		client := wire.NewClient(wire.ClientConfig{
			BaseURL: *targetURL,
			Token:   token,
			Timeout: timeout,
		})
		ctx := context.Background()
		if v.Trace != nil {
			ctx = wire.WithTraceContext(ctx, *v.Trace)
		}
		omit := make(map[string]struct{}, len(v.OmitArgs))
		for _, k := range v.OmitArgs {
			omit[k] = struct{}{}
		}
		callArgs := make(map[string]any, len(v.Args))
		for k, val := range v.Args {
			if _, skip := omit[k]; !skip {
				callArgs[k] = val
			}
		}
		var res json.RawMessage
		err := client.Call(ctx, peer.InterfaceName, peer.InterfaceName, v.Method, callArgs, &res)
		var out peer.DriverOutcome
		if err == nil {
			out = peer.DriverOutcome{ID: v.ID, Outcome: "ok", Result: res}
		} else {
			out = driverOutcomeFromWireError(v.ID, err)
			if overrideDetails != "" && v.ID == "call-fail-logical-simple" {
				out.Details = json.RawMessage(overrideDetails)
			}
		}
		if err := enc.Encode(out); err != nil {
			return 1
		}
	}
	return 0
}

func driverOutcomeFromWireError(id string, err error) peer.DriverOutcome {
	switch e := err.(type) {
	case *wire.RemoteError:
		return peer.DriverOutcome{ID: id, Outcome: "error", Category: "remote", Status: http.StatusOK, Code: e.Code, Message: e.Message, Details: e.Details}
	case *wire.AuthError:
		return peer.DriverOutcome{ID: id, Outcome: "error", Category: "auth", Status: e.Status, Code: e.Code, Message: e.Message}
	case *wire.ContractError:
		return peer.DriverOutcome{ID: id, Outcome: "error", Category: "contract", Status: e.Status, Code: e.Code, Message: e.Message}
	case *wire.TransportError:
		return peer.DriverOutcome{ID: id, Outcome: "error", Category: "transport", Status: e.Status, Code: e.Code, Message: e.Message}
	default:
		return peer.DriverOutcome{ID: id, Outcome: "error", Category: "transport", Message: err.Error()}
	}
}

func runHelperBrokenDriver(args []string, sendOmitted, wrongCT bool) int {
	fs := flag.NewFlagSet("driver", flag.ContinueOnError)
	targetURL := fs.String("target-url", "", "")
	vectorsPath := fs.String("vectors", "", "")
	skipFaults := fs.Bool("skip-faults", false, "")
	skipForward := fs.Bool("skip-forward", false, "")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	suite, err := peer.LoadVectorSuite(*vectorsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load vectors: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(os.Stdout)
	hc := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	for _, v := range suite.Vectors {
		if v.Kind != "call" {
			continue
		}
		if *skipFaults && v.PeerFault != nil {
			continue
		}
		if *skipForward && v.RequiresForwardPeer {
			continue
		}
		callArgs := make(map[string]json.RawMessage, len(v.Args))
		for k, val := range v.Args {
			callArgs[k] = val
		}
		if sendOmitted && len(v.OmitArgs) > 0 {
			callArgs["label"] = json.RawMessage(`"default"`)
			callArgs["tag"] = json.RawMessage(`null`)
			callArgs["count"] = json.RawMessage(`7`)
		}
		payload, _ := json.Marshal(map[string]any{"args": callArgs})
		req, _ := http.NewRequest(http.MethodPost, strings.TrimRight(*targetURL, "/")+"/_caravan/rpc/Conformance/"+v.Method, bytes.NewReader(payload))
		if wrongCT {
			req.Header.Set("Content-Type", "text/plain")
		} else {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-Caravan-Rpc-Version", "2")
		req.Header.Set("X-Caravan-Rpc-Interface", "Conformance")
		req.Header.Set("Authorization", "Bearer "+suite.SharedToken)
		if v.Trace != nil {
			req.Header.Set("traceparent", v.Trace.Traceparent)
			req.Header.Set("tracestate", v.Trace.Tracestate)
		}
		resp, err := hc.Do(req)
		if err != nil {
			_ = enc.Encode(peer.DriverOutcome{ID: v.ID, Outcome: "error", Category: "transport", Message: err.Error()})
			continue
		}
		resp.Body.Close()
		code := ""
		if v.Expect.Code != nil {
			code = *v.Expect.Code
		}
		msg := ""
		if v.Expect.Message != nil {
			msg = *v.Expect.Message
		}
		out := peer.DriverOutcome{
			ID:       v.ID,
			Outcome:  v.Expect.Outcome,
			Result:   v.Expect.Result,
			Category: v.Expect.Category,
			Status:   v.Expect.Status,
			Code:     code,
			Message:  msg,
			Details:  v.Expect.Details,
		}
		_ = enc.Encode(out)
	}
	return 0
}

func runHelperStdoutOnlyDriver(args []string) int {
	fs := flag.NewFlagSet("driver", flag.ContinueOnError)
	_ = fs.String("target-url", "", "")
	vectorsPath := fs.String("vectors", "", "")
	skipFaults := fs.Bool("skip-faults", false, "")
	skipForward := fs.Bool("skip-forward", false, "")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	suite, err := peer.LoadVectorSuite(*vectorsPath)
	if err != nil {
		return 1
	}
	enc := json.NewEncoder(os.Stdout)
	for _, v := range suite.Vectors {
		if v.Kind != "call" {
			continue
		}
		if *skipFaults && v.PeerFault != nil {
			continue
		}
		if *skipForward && v.RequiresForwardPeer {
			continue
		}
		code := ""
		if v.Expect.Code != nil {
			code = *v.Expect.Code
		}
		msg := ""
		if v.Expect.Message != nil {
			msg = *v.Expect.Message
		}
		_ = enc.Encode(peer.DriverOutcome{
			ID:       v.ID,
			Outcome:  v.Expect.Outcome,
			Result:   v.Expect.Result,
			Category: v.Expect.Category,
			Status:   v.Expect.Status,
			Code:     code,
			Message:  msg,
			Details:  v.Expect.Details,
		})
	}
	return 0
}

func buildRunnerAndDriver(t *testing.T) (string, string) {
	t.Helper()
	binDir := t.TempDir()
	runnerBin := filepath.Join(binDir, "runner")
	driverBin := filepath.Join(binDir, "independent-driver")

	if out, err := exec.Command("go", "build", "-o", runnerBin, "./runner").CombinedOutput(); err != nil {
		t.Fatalf("build runner: %v\n%s", err, string(out))
	}
	if out, err := exec.Command("go", "build", "-o", driverBin, "./testdata/independent_driver").CombinedOutput(); err != nil {
		t.Fatalf("build independent_driver: %v\n%s", err, string(out))
	}
	return runnerBin, driverBin
}

func TestIndependentDriverHasZeroCaravanImports(t *testing.T) {
	cmd := exec.Command("go", "list", "-f", `{{join .Deps "\n"}}`, "./testdata/independent_driver")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, string(out))
	}
	for _, dep := range strings.Split(string(out), "\n") {
		dep = strings.TrimSpace(dep)
		if strings.Contains(dep, "github.com/paulxiep/caravan") {
			t.Fatalf("independent_driver must not import any caravan/conformance package, found %q", dep)
		}
	}
}

func TestRunnerSelfTestAndIndependentDriver(t *testing.T) {
	runnerBin, driverBin := buildRunnerAndDriver(t)

	if out, err := exec.Command(runnerBin, "--vectors", "vectors/wire-v2.json", "--self-test").CombinedOutput(); err != nil {
		t.Fatalf("runner --self-test failed: %v\n%s", err, string(out))
	}
	if out, err := exec.Command(runnerBin, "--vectors", "vectors/wire-v2.json", "--client-cmd", driverBin).CombinedOutput(); err != nil {
		t.Fatalf("runner --client-cmd independent_driver failed: %v\n%s", err, string(out))
	}
}

func TestVectorSuiteRejectsInvalidRawBodyFixtures(t *testing.T) {
	const suite = `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":64,"vectors":[{"id":"r","kind":"server-raw","description":"request","http_method":"POST","path":"/_caravan/rpc/Conformance/ping",%s,"expect":{"outcome":"ok","status":200}}]}`
	for _, fixture := range []string{
		`"raw_body":"","repeat_body_bytes":0`,
		`"raw_body":"x","raw_body_base64":""`,
		`"repeat_body_bytes":1,"raw_body_base64":"eA=="`,
		`"repeat_body_bytes":-1`,
		`"pad_body_to_bytes":12`,
		`"raw_body":"é","pad_body_to_bytes":1`,
		`"raw_body":"","pad_body_to_bytes":null`,
		`"raw_body":null`,
		`"raw_body_base64":"eA"`,
	} {
		if _, err := peer.ParseVectorSuite([]byte(fmt.Sprintf(suite, fixture))); err == nil {
			t.Errorf("accepted invalid body fixture %s", fixture)
		}
	}
}

func TestRunnerRejectsInvalidVectorSuites(t *testing.T) {
	runnerBin, _ := buildRunnerAndDriver(t)
	dir := t.TempDir()

	cases := []struct {
		name string
		body string
	}{
		{
			name: "empty-vectors",
			body: `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[]}`,
		},
		{
			name: "wrong-wire-version",
			body: `{"format":"build.caravanserai.rpc.vectors","wireVersion":1,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"h","kind":"health","description":"d","http_method":"GET","path":"/_caravan/health","expect":{"outcome":"ok","status":200}}]}`,
		},
		{
			name: "unknown-kind-forward-call",
			body: `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"f","kind":"forward-call","description":"d","method":"echo_trace","expect":{"outcome":"ok"}}]}`,
		},
		{
			name: "unknown-top-level-field",
			body: `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"extra":true,"vectors":[{"id":"h","kind":"health","description":"d","http_method":"GET","path":"/_caravan/health","expect":{"outcome":"ok","status":200}}]}`,
		},
		{
			name: "missing-shared-token",
			body: `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"maxBodyBytes":65536,"vectors":[{"id":"h","kind":"health","description":"d","http_method":"GET","path":"/_caravan/health","expect":{"outcome":"ok","status":200}}]}`,
		},
		{
			name: "missing-description",
			body: `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"h","kind":"health","http_method":"GET","path":"/_caravan/health","expect":{"outcome":"ok","status":200}}]}`,
		},
		{
			name: "call-missing-args",
			body: `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"c","kind":"call","description":"d","method":"ping","expect":{"outcome":"ok","result":null}}]}`,
		},
		{
			name: "call-error-missing-category",
			body: `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"c","kind":"call","description":"d","method":"ping","args":{},"expect":{"outcome":"error"}}]}`,
		},
		{
			name: "call-ok-missing-result",
			body: `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"c","kind":"call","description":"d","method":"ping","args":{},"expect":{"outcome":"ok"}}]}`,
		},
		{
			name: "server-raw-missing-code",
			body: `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"r","kind":"server-raw","description":"d","http_method":"POST","path":"/_caravan/rpc/Conformance/ping","raw_body":"{\"args\":{}}","expect":{"outcome":"error","status":400}}]}`,
		},
		{
			name: "server-raw-ok-status-500",
			body: `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"r","kind":"server-raw","description":"d","http_method":"POST","path":"/_caravan/rpc/Conformance/ping","raw_body":"{\"args\":{}}","expect":{"outcome":"ok","status":500}}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".json")
			if err := os.WriteFile(p, []byte(tc.body), 0o644); err != nil {
				t.Fatalf("write suite: %v", err)
			}
			out, err := exec.Command(runnerBin, "--vectors", p, "--self-test").CombinedOutput()
			if err == nil {
				t.Fatalf("expected runner to reject %s, but it succeeded:\n%s", tc.name, string(out))
			}
		})
	}
}

func TestRunnerRejectsBrokenServerResponses(t *testing.T) {
	runnerBin, _ := buildRunnerAndDriver(t)
	dir := t.TempDir()

	t.Run("empty-ready-health-body", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(wire.HeaderWireVersion, wire.Version)
			w.WriteHeader(http.StatusOK)
		}))
		defer ts.Close()
		p := filepath.Join(dir, "health.json")
		suite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"h","kind":"health","description":"d","http_method":"GET","path":"/_caravan/health","expect":{"outcome":"ok","status":200}}]}`
		_ = os.WriteFile(p, []byte(suite), 0o644)
		out, err := exec.Command(runnerBin, "--vectors", p, "--server-url", ts.URL).CombinedOutput()
		if err == nil {
			t.Fatalf("expected runner to reject empty 200 health body, got PASS:\n%s", string(out))
		}
	})

	t.Run("raw-error-missing-ok-field", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(wire.HeaderWireVersion, wire.Version)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"unsupported-version","message":"bad"}}`))
		}))
		defer ts.Close()
		p := filepath.Join(dir, "raw.json")
		suite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"r","kind":"server-raw","description":"d","http_method":"POST","path":"/_caravan/rpc/Conformance/ping","raw_body":"{\"args\":{}}","expect":{"outcome":"error","status":400,"code":"unsupported-version"}}]}`
		_ = os.WriteFile(p, []byte(suite), 0o644)
		out, err := exec.Command(runnerBin, "--vectors", p, "--server-url", ts.URL).CombinedOutput()
		if err == nil {
			t.Fatalf("expected runner to reject raw error missing ok field, got PASS:\n%s", string(out))
		}
	})

	t.Run("rpc-200-missing-version-header", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true,"result":null}`))
		}))
		defer ts.Close()
		p := filepath.Join(dir, "call.json")
		suite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"c","kind":"call","description":"d","method":"ping","args":{},"expect":{"outcome":"ok","result":null}}]}`
		_ = os.WriteFile(p, []byte(suite), 0o644)
		out, err := exec.Command(runnerBin, "--vectors", p, "--server-url", ts.URL).CombinedOutput()
		if err == nil {
			t.Fatalf("expected runner to reject 200 RPC response missing X-Caravan-Rpc-Version header, got PASS:\n%s", string(out))
		}
	})

	t.Run("timeout-vector-rejects-fast-500", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(wire.HeaderWireVersion, wire.Version)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"internal","message":"instant boom"}}`))
		}))
		defer ts.Close()
		p := filepath.Join(dir, "timeout.json")
		suite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"t","kind":"call","description":"timeout test","method":"async_echo","args":{"text":"slow","delay_ms":400},"timeout_ms":80,"expect":{"outcome":"error","category":"transport","timeout":true}}]}`
		_ = os.WriteFile(p, []byte(suite), 0o644)
		out, err := exec.Command(runnerBin, "--vectors", p, "--server-url", ts.URL).CombinedOutput()
		if err == nil {
			t.Fatalf("expected timeout vector to reject fast HTTP 500, got PASS:\n%s", string(out))
		}
	})

	t.Run("health-redirect-307-rejected", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == wire.HealthPath {
				w.Header().Set("Location", "/ready")
				w.WriteHeader(http.StatusTemporaryRedirect)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(wire.HeaderWireVersion, wire.Version)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer ts.Close()
		p := filepath.Join(dir, "health-redir.json")
		suite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"h","kind":"health","description":"health check","http_method":"GET","path":"/_caravan/health","expect":{"outcome":"ok","status":200}}]}`
		_ = os.WriteFile(p, []byte(suite), 0o644)
		out, err := exec.Command(runnerBin, "--vectors", p, "--server-url", ts.URL).CombinedOutput()
		if err == nil {
			t.Fatalf("expected health probe to reject 307 redirect, got PASS:\n%s", string(out))
		}
	})

	t.Run("startup-deadline-enforced", func(t *testing.T) {
		selfBin, err := os.Executable()
		if err != nil {
			t.Fatalf("os.Executable: %v", err)
		}
		p := filepath.Join(dir, "slow-health.json")
		suite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"h","kind":"health","description":"health check","http_method":"GET","path":"/_caravan/health","expect":{"outcome":"ok","status":200}}]}`
		_ = os.WriteFile(p, []byte(suite), 0o644)
		start := time.Now()
		cmd := exec.Command(runnerBin, "--vectors", p, "--server-cmd", selfBin, "--startup-timeout", "40ms")
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=server-slow-health")
		out, err := cmd.CombinedOutput()
		elapsed := time.Since(start)
		if err == nil {
			t.Fatalf("expected slow health server to fail 40ms startup deadline, got PASS in %s:\n%s", elapsed, string(out))
		}
		if elapsed > 500*time.Millisecond {
			t.Fatalf("expected startup deadline to bound request promptly, took %s", elapsed)
		}
	})
}

func TestRunnerRejectsDriverViolatingArgsOrHeaders(t *testing.T) {
	runnerBin, _ := buildRunnerAndDriver(t)
	selfBin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	t.Run("driver-sends-omitted-args", func(t *testing.T) {
		cmd := exec.Command(runnerBin, "--vectors", "vectors/wire-v2.json", "--client-cmd", selfBin)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=driver-send-omitted-args")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected runner to reject driver sending omitted args, got PASS:\n%s", string(out))
		}
		if !strings.Contains(string(out), "omitted argument") {
			t.Fatalf("expected omitted argument failure, got:\n%s", string(out))
		}
	})

	t.Run("driver-wrong-content-type", func(t *testing.T) {
		cmd := exec.Command(runnerBin, "--vectors", "vectors/wire-v2.json", "--client-cmd", selfBin)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=driver-wrong-content-type")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected runner to reject driver with wrong Content-Type, got PASS:\n%s", string(out))
		}
		if !strings.Contains(string(out), "Content-Type") {
			t.Fatalf("expected Content-Type failure, got:\n%s", string(out))
		}
	})
}

func TestRunnerPairVerifiesTrafficAndDownstreamHop(t *testing.T) {
	runnerBin, driverBin := buildRunnerAndDriver(t)
	selfBin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	t.Run("valid-pair-passes", func(t *testing.T) {
		pairSpec := fmt.Sprintf("ind:%s=go:%s", driverBin, selfBin)
		cmd := exec.Command(runnerBin, "--vectors", "vectors/wire-v2.json", "--pair", pairSpec)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=real-server")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("expected valid --pair to pass: %v\n%s", err, string(out))
		}
	})

	t.Run("fake-driver-zero-requests-fails", func(t *testing.T) {
		pairSpec := fmt.Sprintf("fake:%s=go:%s", selfBin, selfBin)
		cmd := exec.Command(runnerBin, "--vectors", "vectors/wire-v2.json", "--pair", pairSpec)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=pair-stdout-only-vs-real-server")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected --pair with stdout-only driver to fail, got PASS:\n%s", string(out))
		}
		if !strings.Contains(string(out), "pair proxy observed 0 RPC request") {
			t.Fatalf("expected proxy zero-request failure, got:\n%s", string(out))
		}
	})

	t.Run("fake-server-no-downstream-hop-fails", func(t *testing.T) {
		pairSpec := fmt.Sprintf("ind:%s=fake:%s", driverBin, selfBin)
		cmd := exec.Command(runnerBin, "--vectors", "vectors/wire-v2.json", "--pair", pairSpec)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=fake-noforward-server")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected --pair with fake no-forward server to fail, got PASS:\n%s", string(out))
		}
		if !strings.Contains(string(out), "downstream peer received 0 request") {
			t.Fatalf("expected downstream peer zero-request failure, got:\n%s", string(out))
		}
	})

	t.Run("pair-wrong-result-value-fails", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "ping.json")
		suite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"call-ping","kind":"call","description":"ping","method":"ping","args":{},"expect":{"outcome":"ok","result":null}}]}`
		_ = os.WriteFile(p, []byte(suite), 0o644)
		pairSpec := fmt.Sprintf("lying:%s=bad:%s", selfBin, selfBin)
		cmd := exec.Command(runnerBin, "--vectors", p, "--pair", pairSpec)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=pair-lying-driver-vs-wrong-result-server")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected --pair to reject server returning wrong result value, got PASS:\n%s", string(out))
		}
		if !strings.Contains(string(out), "server result mismatch") {
			t.Fatalf("expected server result mismatch failure, got:\n%s", string(out))
		}
	})

	t.Run("pair-500-error-on-ok-vector-fails", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "ping.json")
		suite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"call-ping","kind":"call","description":"ping","method":"ping","args":{},"expect":{"outcome":"ok","result":null}}]}`
		_ = os.WriteFile(p, []byte(suite), 0o644)
		pairSpec := fmt.Sprintf("lying:%s=bad:%s", selfBin, selfBin)
		cmd := exec.Command(runnerBin, "--vectors", p, "--pair", pairSpec)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=pair-lying-driver-vs-500-server")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected --pair to reject server returning HTTP 500 on ok vector, got PASS:\n%s", string(out))
		}
		if !strings.Contains(string(out), "expected server HTTP 200, got 500") {
			t.Fatalf("expected HTTP 200 vs 500 failure, got:\n%s", string(out))
		}
	})

	t.Run("downstream-wrong-text-arg-fails", func(t *testing.T) {
		pairSpec := fmt.Sprintf("ind:%s=bad:%s", driverBin, selfBin)
		cmd := exec.Command(runnerBin, "--vectors", "vectors/wire-v2.json", "--pair", pairSpec)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=server-wrong-downstream-text")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected --pair to reject server sending wrong downstream text arg, got PASS:\n%s", string(out))
		}
		if !strings.Contains(string(out), "downstream expected text=") {
			t.Fatalf("expected downstream text mismatch failure, got:\n%s", string(out))
		}
	})
}

func TestRunnerAllowsConsecutiveIdenticalVectorsAndCatchesRetries(t *testing.T) {
	runnerBin, driverBin := buildRunnerAndDriver(t)
	selfBin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	p := filepath.Join(t.TempDir(), "two-pings.json")
	suite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"ping-first","kind":"call","description":"first ping","method":"ping","args":{},"expect":{"outcome":"ok","result":null}},{"id":"ping-second","kind":"call","description":"second ping","method":"ping","args":{},"expect":{"outcome":"ok","result":null}}]}`
	if err := os.WriteFile(p, []byte(suite), 0o644); err != nil {
		t.Fatalf("write suite: %v", err)
	}

	if out, err := exec.Command(runnerBin, "--vectors", p, "--self-test").CombinedOutput(); err != nil {
		t.Fatalf("two consecutive pings should pass --self-test: %v\n%s", err, string(out))
	}
	if out, err := exec.Command(runnerBin, "--vectors", p, "--client-cmd", driverBin).CombinedOutput(); err != nil {
		t.Fatalf("two consecutive pings should pass --client-cmd: %v\n%s", err, string(out))
	}

	retryCmd := exec.Command(runnerBin, "--vectors", p, "--client-cmd", selfBin)
	retryCmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=driver-retry-once")
	if out, err := retryCmd.CombinedOutput(); err == nil {
		t.Fatalf("retrying driver sending 3 requests for 2 vectors should fail, got PASS:\n%s", string(out))
	}
}

func TestRunnerRound3Regressions(t *testing.T) {
	runnerBin, _ := buildRunnerAndDriver(t)
	selfBin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := t.TempDir()

	t.Run("3x-timeout-driver-fails-client-cmd", func(t *testing.T) {
		cmd := exec.Command(runnerBin, "--vectors", "vectors/wire-v2.json", "--client-cmd", selfBin)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=driver-3x-timeout")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected 3x timeout driver to fail --client-cmd, got PASS:\n%s", string(out))
		}
		if !strings.Contains(string(out), "outside expected window") {
			t.Fatalf("expected timeout window error, got:\n%s", string(out))
		}
	})

	t.Run("3x-timeout-driver-fails-pair", func(t *testing.T) {
		pairSpec := fmt.Sprintf("late:%s=go:%s", selfBin, selfBin)
		cmd := exec.Command(runnerBin, "--vectors", "vectors/wire-v2.json", "--pair", pairSpec)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=pair-3x-timeout-vs-real-server")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected 3x timeout driver to fail --pair, got PASS:\n%s", string(out))
		}
		if !strings.Contains(string(out), "outside expected window") {
			t.Fatalf("expected timeout window error, got:\n%s", string(out))
		}
	})

	noDetailsSuite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"conformance-secret-token","maxBodyBytes":65536,"vectors":[{"id":"call-fail-logical-simple","kind":"call","description":"no details","method":"fail_logical","args":{"code":"CardDeclined","message":"insufficient funds","with_details":false},"expect":{"outcome":"error","category":"remote","code":"CardDeclined","message":"insufficient funds","details":null}}]}`
	noDetailsPath := filepath.Join(dir, "no-details.json")
	if err := os.WriteFile(noDetailsPath, []byte(noDetailsSuite), 0o644); err != nil {
		t.Fatalf("write no-details suite: %v", err)
	}

	t.Run("no-details-server-populated-details-fails", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(wire.HeaderWireVersion, wire.Version)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"CardDeclined","message":"insufficient funds","details":{"extra":true}}}`))
		}))
		defer ts.Close()
		out, err := exec.Command(runnerBin, "--vectors", noDetailsPath, "--server-url", ts.URL).CombinedOutput()
		if err == nil {
			t.Fatalf("expected server with unexpected details to fail, got PASS:\n%s", string(out))
		}
	})

	t.Run("no-details-server-null-details-fails-wire-omission", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(wire.HeaderWireVersion, wire.Version)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"CardDeclined","message":"insufficient funds","details":null}}`))
		}))
		defer ts.Close()
		out, err := exec.Command(runnerBin, "--vectors", noDetailsPath, "--server-url", ts.URL).CombinedOutput()
		if err == nil {
			t.Fatalf("expected server sending details:null on wire to fail omission check, got PASS:\n%s", string(out))
		}
	})

	t.Run("no-details-pair-server-populated-details-fails", func(t *testing.T) {
		pairSpec := fmt.Sprintf("lying:%s=bad:%s", selfBin, selfBin)
		cmd := exec.Command(runnerBin, "--vectors", noDetailsPath, "--pair", pairSpec)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=pair-lying-driver-vs-unexpected-details-server")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected --pair to reject server sending unexpected details, got PASS:\n%s", string(out))
		}
		if !strings.Contains(string(out), "expected server error.details to be omitted") {
			t.Fatalf("expected wire details omission failure, got:\n%s", string(out))
		}
	})

	t.Run("no-details-driver-populated-details-fails", func(t *testing.T) {
		cmd := exec.Command(runnerBin, "--vectors", noDetailsPath, "--client-cmd", selfBin)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=driver-emit-populated-details")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected driver emitting populated details to fail, got PASS:\n%s", string(out))
		}
	})

	t.Run("no-details-driver-null-details-passes", func(t *testing.T) {
		cmd := exec.Command(runnerBin, "--vectors", noDetailsPath, "--client-cmd", selfBin)
		cmd.Env = append(os.Environ(), "CARAVAN_CONFORMANCE_HELPER_MODE=driver-emit-null-details")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("expected driver emitting details:null in JSONL to pass: %v\n%s", err, string(out))
		}
	})

	t.Run("server-raw-ok-ping-passes-and-checks-result", func(t *testing.T) {
		srv, err := peer.NewConformanceServer(wire.ServerConfig{
			AuthMode:     wire.AuthBearer,
			SharedToken:  "t",
			MaxBodyBytes: 65536,
		}, nil)
		if err != nil {
			t.Fatalf("create server: %v", err)
		}
		ts := httptest.NewServer(srv)
		defer ts.Close()

		rawPingPath := filepath.Join(dir, "raw-ping-ok.json")
		rawPingSuite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"raw-ping-with-result","kind":"server-raw","description":"raw ping expecting null","http_method":"POST","path":"/_caravan/rpc/Conformance/ping","headers":{"Content-Type":"application/json","X-Caravan-Rpc-Version":"2","X-Caravan-Rpc-Interface":"Conformance","Authorization":"Bearer t"},"raw_body":"{\"args\":{}}","expect":{"outcome":"ok","status":200,"result":null}},{"id":"raw-ping-no-result-field","kind":"server-raw","description":"raw ping without result field","http_method":"POST","path":"/_caravan/rpc/Conformance/ping","headers":{"Content-Type":"application/json","X-Caravan-Rpc-Version":"2","X-Caravan-Rpc-Interface":"Conformance","Authorization":"Bearer t"},"raw_body":"{\"args\":{}}","expect":{"outcome":"ok","status":200}}]}`
		_ = os.WriteFile(rawPingPath, []byte(rawPingSuite), 0o644)
		if out, err := exec.Command(runnerBin, "--vectors", rawPingPath, "--server-url", ts.URL).CombinedOutput(); err != nil {
			t.Fatalf("expected successful server-raw ping to pass: %v\n%s", err, string(out))
		}

		badResultPath := filepath.Join(dir, "raw-ping-wrong-result.json")
		badResultSuite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"raw-ping-mismatch","kind":"server-raw","description":"raw ping expecting wrong result","http_method":"POST","path":"/_caravan/rpc/Conformance/ping","headers":{"Content-Type":"application/json","X-Caravan-Rpc-Version":"2","X-Caravan-Rpc-Interface":"Conformance","Authorization":"Bearer t"},"raw_body":"{\"args\":{}}","expect":{"outcome":"ok","status":200,"result":"not-null"}}]}`
		_ = os.WriteFile(badResultPath, []byte(badResultSuite), 0o644)
		if out, err := exec.Command(runnerBin, "--vectors", badResultPath, "--server-url", ts.URL).CombinedOutput(); err == nil {
			t.Fatalf("expected server-raw ping with mismatched result to fail, got PASS:\n%s", string(out))
		}
	})

	t.Run("contract-400-details-omission-server-mode", func(t *testing.T) {
		contractNoDetailsPath := filepath.Join(dir, "contract-400-no-details.json")
		contractSuite := `{"format":"build.caravanserai.rpc.vectors","wireVersion":2,"sharedToken":"t","maxBodyBytes":65536,"vectors":[{"id":"call-contract-400","kind":"call","description":"contract 400 must omit details","method":"echo_optional","args":{},"expect":{"outcome":"error","category":"contract","status":400,"code":"bad-argument","details":null}}]}`
		_ = os.WriteFile(contractNoDetailsPath, []byte(contractSuite), 0o644)

		okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(wire.HeaderWireVersion, wire.Version)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"bad-argument","message":"missing req"}}`))
		}))
		defer okSrv.Close()
		if out, err := exec.Command(runnerBin, "--vectors", contractNoDetailsPath, "--server-url", okSrv.URL).CombinedOutput(); err != nil {
			t.Fatalf("expected 400 omitting details to pass: %v\n%s", err, string(out))
		}

		badDetailsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(wire.HeaderWireVersion, wire.Version)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"bad-argument","message":"missing req","details":{"field":"req"}}}`))
		}))
		defer badDetailsSrv.Close()
		if out, err := exec.Command(runnerBin, "--vectors", contractNoDetailsPath, "--server-url", badDetailsSrv.URL).CombinedOutput(); err == nil {
			t.Fatalf("expected 400 with populated details to fail, got PASS:\n%s", string(out))
		}

		nullDetailsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set(wire.HeaderWireVersion, wire.Version)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"bad-argument","message":"missing req","details":null}}`))
		}))
		defer nullDetailsSrv.Close()
		if out, err := exec.Command(runnerBin, "--vectors", contractNoDetailsPath, "--server-url", nullDetailsSrv.URL).CombinedOutput(); err == nil {
			t.Fatalf("expected 400 with explicit details:null on wire to fail, got PASS:\n%s", string(out))
		}
	})
}

// serveAnnounced is a helper server's side of the runner's server-command
// protocol: bind addr, announce listening on standard output, then serve h.
func serveAnnounced(addr string, h http.Handler) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	line, _ := json.Marshal(map[string]any{"event": "listening", "address": ln.Addr().String(), "port": port})
	fmt.Println(string(line))
	return http.Serve(ln, h)
}

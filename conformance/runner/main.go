// Command runner executes the Caravan RPC Wire 2 conformance vector suite
// against a server under test, an external client driver, or live client=server
// pairings.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
)

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

type capturingRoundTripper struct {
	base     http.RoundTripper
	exchange peer.RecordedExchange
}

func (c *capturingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := c.base.RoundTrip(req)
	if err != nil {
		c.exchange = peer.RecordedExchange{
			Duration: time.Since(start),
		}
		return nil, err
	}
	rawBody, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	c.exchange = peer.RecordedExchange{
		ResponseStatus:  resp.StatusCode,
		ResponseHeaders: resp.Header.Clone(),
		ResponseBody:    append([]byte(nil), rawBody...),
		Duration:        time.Since(start),
	}
	if readErr != nil {
		return nil, readErr
	}
	resp.Body = io.NopCloser(bytes.NewReader(rawBody))
	return resp, nil
}

var rawHTTPClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func main() {
	vectorsPath := flag.String("vectors", "vectors/wire-v2.json", "Path to Wire 2 conformance vectors JSON.")
	selfTest := flag.Bool("self-test", false, "Run full server, draining, 2-hop trace, and client-driver checks against the Go reference peer.")
	serverURL := flag.String("server-url", "", "Run server vectors against an already-running Wire 2 server URL.")
	serverCmd := flag.String("server-cmd", "", "Spawn a server command, wait for /_caravan/health, and run server vectors against it.")
	clientCmd := flag.String("client-cmd", "", "Run an external client driver command against the fault-injecting Go reference peer.")
	startupTimeout := flag.Duration("startup-timeout", 15*time.Second, "Wire 2 modes: maximum time to wait for a spawned server's /_caravan/health to answer 200. Not related to --startup-cmd.")
	startupVectors := flag.String("startup-vectors", "vectors/startup.json", "Path to the start-up contract vectors JSON (used with --startup-cmd and --startup-provider-cmd).")
	startupCmd := flag.String("startup-cmd", "", "Start-up process mode: run every process case of --startup-vectors against this fixture command, which speaks the process-driver protocol (startup-driver.md). Each case gets a fresh child with only its own settings plus PATH and HOME.")
	startupWait := flag.Duration("startup-wait", 10*time.Second, "Start-up process and pair modes: deadline for each wait (an event, a held call, a child's health or exit).")
	startupProviderCmd := flag.String("startup-provider-cmd", "", "Start-up pair mode, with --startup-caller-cmd: run every pair case of --startup-vectors, starting this provider command and the caller command as two fresh children with only their own settings plus PATH and HOME.")
	startupCallerCmd := flag.String("startup-caller-cmd", "", "Start-up pair mode, with --startup-provider-cmd: the caller command, which makes one call and writes its outcome as one JSON line (startup-driver.md).")
	var pairs multiFlag
	flag.Var(&pairs, "pair", "Repeatable live pairing in the form client-name:client-cmd=server-name:server-cmd.")
	flag.Parse()

	const usage = "usage: runner --vectors <path> (--self-test | --server-url <url> | --server-cmd <cmd> | --client-cmd <cmd> | --pair <c:cmd=s:cmd>)\n" +
		"       runner --startup-vectors <path> --startup-cmd <cmd>\n" +
		"       runner --startup-vectors <path> --startup-provider-cmd <cmd> --startup-caller-cmd <cmd>"
	if (*startupProviderCmd == "") != (*startupCallerCmd == "") {
		fmt.Fprintln(os.Stderr, "--startup-provider-cmd and --startup-caller-cmd are given together\n"+usage)
		os.Exit(2)
	}
	startupPair := *startupProviderCmd != ""
	if !*selfTest && *serverURL == "" && *serverCmd == "" && *clientCmd == "" && len(pairs) == 0 && *startupCmd == "" && !startupPair {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}

	var failed bool
	if *startupCmd != "" || startupPair {
		startupSuite, err := LoadStartupSuite(*startupVectors)
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL: load start-up vectors %s: %v\n", *startupVectors, err)
			os.Exit(1)
		}
		if *startupCmd != "" {
			if err := runStartupProcessCases(startupSuite, *startupCmd, *startupWait); err != nil {
				fmt.Fprintf(os.Stderr, "FAIL [startup-cmd]: %v\n", err)
				failed = true
			} else {
				fmt.Println("PASS [startup-cmd]")
			}
		}
		if startupPair {
			if err := runStartupPairCases(startupSuite, *startupProviderCmd, *startupCallerCmd, *startupWait); err != nil {
				fmt.Fprintf(os.Stderr, "FAIL [startup-pair]: %v\n", err)
				failed = true
			} else {
				fmt.Println("PASS [startup-pair]")
			}
		}
		if !*selfTest && *serverURL == "" && *serverCmd == "" && *clientCmd == "" && len(pairs) == 0 {
			if failed {
				os.Exit(1)
			}
			return
		}
	}

	suite, err := peer.LoadVectorSuite(*vectorsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: load vectors %s: %v\n", *vectorsPath, err)
		os.Exit(1)
	}

	if *selfTest {
		if err := runSelfTest(suite, *vectorsPath); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [self-test]: %v\n", err)
			failed = true
		} else {
			fmt.Println("PASS [self-test]")
		}
	}
	if *serverURL != "" {
		if err := runServerVectors(suite, *serverURL, false, nil); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [server-url %s]: %v\n", *serverURL, err)
			failed = true
		} else {
			fmt.Printf("PASS [server-url %s]\n", *serverURL)
		}
	}
	if *serverCmd != "" {
		if err := runServerCmd(suite, *serverCmd, *startupTimeout); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [server-cmd]: %v\n", err)
			failed = true
		} else {
			fmt.Println("PASS [server-cmd]")
		}
	}
	if *clientCmd != "" {
		if err := runClientCmd(suite, *vectorsPath, *clientCmd); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [client-cmd]: %v\n", err)
			failed = true
		} else {
			fmt.Println("PASS [client-cmd]")
		}
	}
	for _, spec := range pairs {
		if err := runPair(suite, *vectorsPath, spec, *startupTimeout); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [pair %s]: %v\n", spec, err)
			failed = true
		} else {
			fmt.Printf("PASS [pair %s]\n", spec)
		}
	}
	if failed {
		os.Exit(1)
	}
}

func runSelfTest(suite *peer.VectorSuite, vectorsPath string) error {
	// Start downstream peer B for 2-hop trace forwarding.
	downstreamSrv, err := peer.NewConformanceServer(wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  suite.SharedToken,
		MaxBodyBytes: suite.MaxBodyBytes,
	}, nil)
	if err != nil {
		return fmt.Errorf("create downstream server: %w", err)
	}
	downstreamRec := peer.NewRequestRecorder(downstreamSrv)
	downstreamTS := httptest.NewServer(downstreamRec)
	defer downstreamTS.Close()

	downstreamClient := wire.NewClient(wire.ClientConfig{
		BaseURL: downstreamTS.URL,
		Token:   suite.SharedToken,
	})

	// Start upstream peer A.
	upstreamSrv, err := peer.NewConformanceServer(wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  suite.SharedToken,
		MaxBodyBytes: suite.MaxBodyBytes,
	}, downstreamClient)
	if err != nil {
		return fmt.Errorf("create upstream server: %w", err)
	}
	upstreamTS := httptest.NewServer(upstreamSrv)
	defer upstreamTS.Close()

	// 1. Server vectors (health, 8-step raw precedence, and call vectors including 2-hop trace).
	if err := runServerVectors(suite, upstreamTS.URL, true, downstreamRec); err != nil {
		return fmt.Errorf("server checks: %w", err)
	}
	downstreamRec.Reset()

	// 2. Draining check (Step 3 beats Step 4 and Step 6, health returns 503 with zero interface names).
	upstreamSrv.SetDraining(true)
	if err := verifyDraining(upstreamTS.URL, suite.SharedToken); err != nil {
		return fmt.Errorf("draining check: %w", err)
	}
	upstreamSrv.SetDraining(false)

	// 3. Reference Go client driver against fault-injecting peer.
	callVectors := selectCallVectors(suite, false, false)
	if len(callVectors) == 0 {
		return errors.New("vector suite contains no call vectors")
	}
	faultPeer := peer.NewFaultPeer(upstreamSrv, callVectors)
	faultTS := httptest.NewServer(faultPeer)
	defer faultTS.Close()

	var out bytes.Buffer
	if err := peer.RunGoClientDriver(faultTS.URL, vectorsPath, false, false, &out); err != nil {
		return fmt.Errorf("go client driver: %w", err)
	}
	if err := verifyClientRun(suite, callVectors, faultPeer, out.Bytes()); err != nil {
		return err
	}
	return verifyDownstreamRequests(suite.SharedToken, callVectors, downstreamRec)
}

func verifyDraining(baseURL, token string) error {
	ctx, cancel := context.WithTimeout(context.Background(), wire.DefaultClientTimeout)
	defer cancel()

	resp, body, err := doHTTP(ctx, http.MethodGet, baseURL+wire.HealthPath, nil, "")
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		return fmt.Errorf("draining health expected 503, got %d (%s)", resp.StatusCode, body)
	}
	if err := wire.ValidateResponseHeaders(resp.Header); err != nil {
		return fmt.Errorf("draining health headers: %w", err)
	}
	code, _, _, err := wire.ValidateErrorEnvelope([]byte(body))
	if err != nil {
		return fmt.Errorf("draining health envelope (%s): %w", body, err)
	}
	if code != wire.CodeUnavailable {
		return fmt.Errorf("draining health expected code %q, got %q", wire.CodeUnavailable, code)
	}
	if strings.Contains(body, peer.InterfaceName) {
		return fmt.Errorf("draining health leaked interface name: %s", body)
	}

	resp2, body2, err := doHTTP(ctx, http.MethodPost, baseURL+"/_caravan/rpc/Unknown/missing", map[string]string{
		"Content-Type":           "application/json",
		wire.HeaderWireVersion:   wire.Version,
		wire.HeaderInterface:     "Unknown@9.9.9",
		wire.HeaderAuthorization: "Bearer " + token,
	}, strings.Repeat("x", 70000))
	if err != nil {
		return err
	}
	if resp2.StatusCode != http.StatusServiceUnavailable {
		return fmt.Errorf("draining RPC expected 503, got %d (%s)", resp2.StatusCode, body2)
	}
	if err := wire.ValidateResponseHeaders(resp2.Header); err != nil {
		return fmt.Errorf("draining RPC headers: %w", err)
	}
	code2, _, _, err := wire.ValidateErrorEnvelope([]byte(body2))
	if err != nil {
		return fmt.Errorf("draining RPC envelope (%s): %w", body2, err)
	}
	if code2 != wire.CodeUnavailable {
		return fmt.Errorf("draining RPC expected code %q, got %q", wire.CodeUnavailable, code2)
	}
	if strings.Contains(body2, peer.InterfaceName) {
		return fmt.Errorf("draining RPC leaked interface name: %s", body2)
	}
	return nil
}

func runServerVectors(suite *peer.VectorSuite, baseURL string, hasForwardPeer bool, downstreamRec *peer.RequestRecorder) error {
	var invalidKnownBody, invalidUnknownBody string
	var executed int
	var forwardedVectors []peer.Vector

	for _, v := range suite.Vectors {
		switch v.Kind {
		case "health":
			executed++
			probeTimeout := wire.DefaultClientTimeout
			if v.TimeoutMS > 0 {
				probeTimeout = time.Duration(v.TimeoutMS) * time.Millisecond
			}
			probeCtx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			resp, body, err := doHTTP(probeCtx, v.HTTPMethod, strings.TrimRight(baseURL, "/")+v.Path, v.Headers, "")
			cancel()
			if err != nil {
				return fmt.Errorf("%s: %w", v.ID, err)
			}
			if resp.StatusCode != v.Expect.Status {
				return fmt.Errorf("%s: expected HTTP %d, got %d (%s)", v.ID, v.Expect.Status, resp.StatusCode, body)
			}
			if err := wire.ValidateResponseHeaders(resp.Header); err != nil {
				return fmt.Errorf("%s: %w", v.ID, err)
			}
			if v.Expect.Outcome == "ok" {
				if err := wire.ValidateReadyHealthEnvelope([]byte(body)); err != nil {
					return fmt.Errorf("%s: invalid ready health envelope (%s): %w", v.ID, body, err)
				}
			} else {
				code, _, _, err := wire.ValidateErrorEnvelope([]byte(body))
				if err != nil {
					return fmt.Errorf("%s: invalid health error envelope (%s): %w", v.ID, body, err)
				}
				if v.Expect.Code != "" && code != v.Expect.Code {
					return fmt.Errorf("%s: expected health error.code %q, got %q", v.ID, v.Expect.Code, code)
				}
			}
			if strings.Contains(body, peer.InterfaceName) {
				return fmt.Errorf("%s: health body must not contain interface names: %s", v.ID, body)
			}

		case "server-raw":
			executed++
			reqBody := v.RawBody
			switch {
			case v.RawBodyBase64 != nil:
				reqBody = string(v.RawBodyBase64)
			case v.PadBodyToBytes != nil:
				reqBody += strings.Repeat(" ", *v.PadBodyToBytes-len(reqBody))
			case v.RepeatBodyBytes > 0:
				reqBody = `{"args":{"pad":"` + strings.Repeat("a", v.RepeatBodyBytes) + `"}}`
			}
			probeTimeout := wire.DefaultClientTimeout
			if v.TimeoutMS > 0 {
				probeTimeout = time.Duration(v.TimeoutMS) * time.Millisecond
			}
			probeCtx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			resp, body, err := doHTTP(probeCtx, v.HTTPMethod, strings.TrimRight(baseURL, "/")+v.Path, v.Headers, reqBody)
			cancel()
			if err != nil {
				return fmt.Errorf("%s: %w", v.ID, err)
			}
			if resp.StatusCode != v.Expect.Status {
				return fmt.Errorf("%s: expected HTTP %d, got %d (%s)", v.ID, v.Expect.Status, resp.StatusCode, body)
			}
			if err := wire.ValidateResponseHeaders(resp.Header); err != nil {
				return fmt.Errorf("%s: %w", v.ID, err)
			}
			if v.Expect.Outcome == "ok" {
				resRaw, err := wire.ValidateSuccessEnvelope([]byte(body))
				if err != nil {
					return fmt.Errorf("%s: invalid success envelope (%s): %w", v.ID, body, err)
				}
				method, _ := strings.CutPrefix(v.Path, wire.PathPrefix+peer.InterfaceName+"/")
				if len(v.Expect.Result) > 0 && !resultEqual(method, v.Expect.Result, resRaw) {
					return fmt.Errorf("%s: result mismatch\nwant: %s\ngot:  %s", v.ID, string(v.Expect.Result), string(resRaw))
				}
			} else {
				code, msg, details, err := wire.ValidateErrorEnvelope([]byte(body))
				if err != nil {
					return fmt.Errorf("%s: invalid error envelope (%s): %w", v.ID, body, err)
				}
				if code != v.Expect.Code {
					return fmt.Errorf("%s: expected error.code %q, got %q (%s)", v.ID, v.Expect.Code, code, body)
				}
				if v.Expect.Message != "" && msg != v.Expect.Message {
					return fmt.Errorf("%s: expected error.message %q, got %q (%s)", v.ID, v.Expect.Message, msg, body)
				}
				if expectDetailsOmitted(v) {
					if len(details) > 0 {
						return fmt.Errorf("%s: expected error.details to be omitted on the wire, got %s", v.ID, string(details))
					}
				} else if len(v.Expect.Details) > 0 {
					if len(details) == 0 || !jsonEqual(v.Expect.Details, details) {
						return fmt.Errorf("%s: error.details mismatch\nwant: %s\ngot:  %s", v.ID, string(v.Expect.Details), string(details))
					}
				}
			}
			if v.ID == "raw-step2-invalid-auth-known-interface" {
				invalidKnownBody = body
			}
			if v.ID == "raw-step2-invalid-auth-unknown-interface" {
				invalidUnknownBody = body
			}

		case "call":
			if v.PeerFault != nil {
				continue
			}
			if v.RequiresForwardPeer && !hasForwardPeer {
				continue
			}
			executed++
			if v.RequiresForwardPeer {
				forwardedVectors = append(forwardedVectors, v)
			}
			token := suite.SharedToken
			if v.Token != nil {
				token = *v.Token
			}
			timeout := wire.DefaultClientTimeout
			if v.TimeoutMS > 0 {
				timeout = time.Duration(v.TimeoutMS) * time.Millisecond
			}
			capRT := &capturingRoundTripper{base: http.DefaultTransport}
			client := wire.NewClient(wire.ClientConfig{
				BaseURL:    baseURL,
				Token:      token,
				Timeout:    timeout,
				HTTPClient: &http.Client{Transport: capRT},
			})
			ctx := context.Background()
			if v.Trace != nil {
				ctx = wire.WithTraceContext(ctx, *v.Trace)
			}
			rawArgs := buildCallArgs(v)
			args := make(map[string]any, len(rawArgs))
			for k, val := range rawArgs {
				args[k] = val
			}
			var res json.RawMessage
			start := time.Now()
			err := client.Call(ctx, peer.InterfaceName, peer.InterfaceName, v.Method, args, &res)
			elapsed := time.Since(start)
			if err := verifyRecordedServerResponse(v, capRT.exchange); err != nil {
				return err
			}
			outcome := outcomeFromResult(v.ID, res, err)
			if capRT.exchange.ResponseStatus != 0 && capRT.exchange.ResponseStatus != http.StatusOK && len(v.Expect.Details) > 0 && !expectDetailsOmitted(v) {
				if _, _, wireDetails, werr := wire.ValidateErrorEnvelope(capRT.exchange.ResponseBody); werr == nil {
					outcome.Details = wireDetails
				}
			}
			if err := assertOutcome(v, outcome); err != nil {
				return err
			}
			if v.Expect.Timeout {
				if !errors.Is(err, context.DeadlineExceeded) {
					return fmt.Errorf("%s: expected context.DeadlineExceeded timeout, got %v", v.ID, err)
				}
				if err := verifyTimeoutDuration(v, elapsed, false); err != nil {
					return err
				}
			}

		default:
			return fmt.Errorf("vector %q: unsupported kind %q", v.ID, v.Kind)
		}
	}

	if executed == 0 {
		return errors.New("no conformance vectors were executed")
	}
	if invalidKnownBody != "" && invalidUnknownBody != "" && invalidKnownBody != invalidUnknownBody {
		return fmt.Errorf("Step 2 401 body differed between known and unknown interface:\nknown:   %s\nunknown: %s", invalidKnownBody, invalidUnknownBody)
	}
	if hasForwardPeer && downstreamRec != nil {
		if err := verifyDownstreamRequests(suite.SharedToken, forwardedVectors, downstreamRec); err != nil {
			return err
		}
	}
	return nil
}

func runServerCmd(suite *peer.VectorSuite, cmdStr string, startupTimeout time.Duration) error {
	// Provide a downstream Go peer so the server under test can pass 2-hop trace forwarding.
	downstreamSrv, err := peer.NewConformanceServer(wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  suite.SharedToken,
		MaxBodyBytes: suite.MaxBodyBytes,
	}, nil)
	if err != nil {
		return fmt.Errorf("create downstream server: %w", err)
	}
	downstreamRec := peer.NewRequestRecorder(downstreamSrv)
	downstreamTS := httptest.NewServer(downstreamRec)
	defer downstreamTS.Close()

	port, err := freePort()
	if err != nil {
		return err
	}
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	cmd, err := startSubprocess(cmdStr, append(os.Environ(),
		fmt.Sprintf("PORT=%d", port),
		fmt.Sprintf("CARAVAN_RPC_BIND_ADDR=127.0.0.1:%d", port),
		"CARAVAN_RPC_SHARED_SECRET="+suite.SharedToken,
		fmt.Sprintf("CARAVAN_RPC_MAX_BODY_BYTES=%d", suite.MaxBodyBytes),
		"CARAVAN_CONFORMANCE_DOWNSTREAM_URL="+downstreamTS.URL,
	))
	if err != nil {
		return err
	}
	defer stopSubprocess(cmd)

	if err := waitHealthy(baseURL, startupTimeout); err != nil {
		return err
	}
	return runServerVectors(suite, baseURL, true, downstreamRec)
}

func runClientCmd(suite *peer.VectorSuite, vectorsPath, cmdStr string) error {
	downstreamSrv, err := peer.NewConformanceServer(wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  suite.SharedToken,
		MaxBodyBytes: suite.MaxBodyBytes,
	}, nil)
	if err != nil {
		return fmt.Errorf("create downstream server: %w", err)
	}
	downstreamRec := peer.NewRequestRecorder(downstreamSrv)
	downstreamTS := httptest.NewServer(downstreamRec)
	defer downstreamTS.Close()

	downstreamClient := wire.NewClient(wire.ClientConfig{
		BaseURL: downstreamTS.URL,
		Token:   suite.SharedToken,
	})
	upstreamSrv, err := peer.NewConformanceServer(wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  suite.SharedToken,
		MaxBodyBytes: suite.MaxBodyBytes,
	}, downstreamClient)
	if err != nil {
		return fmt.Errorf("create upstream server: %w", err)
	}

	callVectors := selectCallVectors(suite, false, false)
	if len(callVectors) == 0 {
		return errors.New("vector suite contains no call vectors")
	}
	faultPeer := peer.NewFaultPeer(upstreamSrv, callVectors)
	faultTS := httptest.NewServer(faultPeer)
	defer faultTS.Close()

	stdout, err := runDriverCommand(cmdStr, faultTS.URL, vectorsPath, false, false)
	if err != nil {
		return err
	}
	if err := verifyClientRun(suite, callVectors, faultPeer, stdout); err != nil {
		return err
	}
	return verifyDownstreamRequests(suite.SharedToken, callVectors, downstreamRec)
}

func runPair(suite *peer.VectorSuite, vectorsPath, spec string, startupTimeout time.Duration) error {
	left, right, ok := strings.Cut(spec, "=")
	if !ok {
		return fmt.Errorf("invalid --pair %q: expected client-name:client-cmd=server-name:server-cmd", spec)
	}
	_, clientCmdStr, okL := strings.Cut(left, ":")
	_, serverCmdStr, okR := strings.Cut(right, ":")
	if !okL || !okR || clientCmdStr == "" || serverCmdStr == "" {
		return fmt.Errorf("invalid --pair %q: expected client-name:client-cmd=server-name:server-cmd", spec)
	}

	downstreamSrv, err := peer.NewConformanceServer(wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  suite.SharedToken,
		MaxBodyBytes: suite.MaxBodyBytes,
	}, nil)
	if err != nil {
		return fmt.Errorf("create downstream server: %w", err)
	}
	downstreamRec := peer.NewRequestRecorder(downstreamSrv)
	downstreamTS := httptest.NewServer(downstreamRec)
	defer downstreamTS.Close()

	port, err := freePort()
	if err != nil {
		return err
	}
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	cmd, err := startSubprocess(serverCmdStr, append(os.Environ(),
		fmt.Sprintf("PORT=%d", port),
		fmt.Sprintf("CARAVAN_RPC_BIND_ADDR=127.0.0.1:%d", port),
		"CARAVAN_RPC_SHARED_SECRET="+suite.SharedToken,
		fmt.Sprintf("CARAVAN_RPC_MAX_BODY_BYTES=%d", suite.MaxBodyBytes),
		"CARAVAN_CONFORMANCE_DOWNSTREAM_URL="+downstreamTS.URL,
	))
	if err != nil {
		return err
	}
	defer stopSubprocess(cmd)

	if err := waitHealthy(baseURL, startupTimeout); err != nil {
		return err
	}

	proxy := peer.NewRecordingProxy(baseURL)
	proxyTS := httptest.NewServer(proxy)
	defer proxyTS.Close()

	stdout, err := runDriverCommand(clientCmdStr, proxyTS.URL, vectorsPath, true, false)
	if err != nil {
		return err
	}
	callVectors := selectCallVectors(suite, true, false)
	if len(callVectors) == 0 {
		return errors.New("vector suite contains no non-fault call vectors")
	}
	outcomes, err := parseDriverOutcomes(stdout)
	if err != nil {
		return err
	}
	if len(outcomes) != len(callVectors) {
		return fmt.Errorf("expected %d driver outcomes, got %d", len(callVectors), len(outcomes))
	}
	exchanges := proxy.Exchanges()
	if len(exchanges) != len(callVectors) {
		return fmt.Errorf("pair proxy observed %d RPC request(s) to selected server, expected %d", len(exchanges), len(callVectors))
	}
	for i, v := range callVectors {
		if outcomes[i].ID != v.ID {
			return fmt.Errorf("outcome[%d] id mismatch: expected %q, got %q", i, v.ID, outcomes[i].ID)
		}
		if err := assertOutcome(v, outcomes[i]); err != nil {
			return err
		}
		if err := verifyRecordedCallRequest(suite, v, exchanges[i].Request); err != nil {
			return err
		}
		if err := verifyRecordedServerResponse(v, exchanges[i]); err != nil {
			return err
		}
	}
	return verifyDownstreamRequests(suite.SharedToken, callVectors, downstreamRec)
}

func verifyClientRun(suite *peer.VectorSuite, callVectors []peer.Vector, fp *peer.FaultPeer, stdout []byte) error {
	outcomes, err := parseDriverOutcomes(stdout)
	if err != nil {
		return err
	}
	if len(outcomes) != len(callVectors) {
		return fmt.Errorf("expected %d driver outcomes, got %d", len(callVectors), len(outcomes))
	}
	recorded := fp.Recorded()
	if len(recorded) != len(callVectors) {
		return fmt.Errorf("reference peer received %d HTTP request(s), expected %d (zero retries)", len(recorded), len(callVectors))
	}

	for i, v := range callVectors {
		if outcomes[i].ID != v.ID {
			return fmt.Errorf("outcome[%d] id mismatch: expected %q, got %q", i, v.ID, outcomes[i].ID)
		}
		if err := assertOutcome(v, outcomes[i]); err != nil {
			return err
		}
		if err := verifyRecordedCallRequest(suite, v, recorded[i]); err != nil {
			return err
		}
		if v.Expect.Timeout {
			if !recorded[i].ClientCanceled {
				return fmt.Errorf("%s: expected client to cancel request at deadline, but request completed without client cancellation", v.ID)
			}
			if err := verifyTimeoutDuration(v, recorded[i].Duration, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func verifyRecordedCallRequest(suite *peer.VectorSuite, v peer.Vector, req peer.RecordedRequest) error {
	if req.Method != http.MethodPost {
		return fmt.Errorf("%s: expected HTTP method POST, got %q", v.ID, req.Method)
	}
	mt, _, err := mime.ParseMediaType(req.Headers.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return fmt.Errorf("%s: expected Content-Type application/json, got %q", v.ID, req.Headers.Get("Content-Type"))
	}
	expectedPath := wire.PathPrefix + peer.InterfaceName + "/" + v.Method
	if req.Path != expectedPath {
		return fmt.Errorf("%s: expected path %q, got %q", v.ID, expectedPath, req.Path)
	}
	if req.Headers.Get(wire.HeaderWireVersion) != wire.Version {
		return fmt.Errorf("%s: expected %s=%s, got %q", v.ID, wire.HeaderWireVersion, wire.Version, req.Headers.Get(wire.HeaderWireVersion))
	}
	if req.Headers.Get(wire.HeaderInterface) != peer.InterfaceName {
		return fmt.Errorf("%s: expected %s=%s, got %q", v.ID, wire.HeaderInterface, peer.InterfaceName, req.Headers.Get(wire.HeaderInterface))
	}
	expectedToken := suite.SharedToken
	if v.Token != nil {
		expectedToken = *v.Token
	}
	if expectedToken != "" && req.Headers.Get(wire.HeaderAuthorization) != "Bearer "+expectedToken {
		return fmt.Errorf("%s: unexpected Authorization header %q", v.ID, req.Headers.Get(wire.HeaderAuthorization))
	}
	if v.Trace != nil {
		if req.Headers.Get(wire.HeaderTraceparent) != v.Trace.Traceparent {
			return fmt.Errorf("%s: expected traceparent %q, got %q", v.ID, v.Trace.Traceparent, req.Headers.Get(wire.HeaderTraceparent))
		}
		if req.Headers.Get(wire.HeaderTracestate) != v.Trace.Tracestate {
			return fmt.Errorf("%s: expected tracestate %q, got %q", v.ID, v.Trace.Tracestate, req.Headers.Get(wire.HeaderTracestate))
		}
	}
	recordedArgs, err := wire.DecodeEnvelopeArgs(req.RawBody)
	if err != nil {
		return fmt.Errorf("%s: recorded request body invalid Wire 2 envelope: %w", v.ID, err)
	}
	for _, omitted := range v.OmitArgs {
		if _, present := recordedArgs[omitted]; present {
			return fmt.Errorf("%s: omitted argument %q was sent on the wire", v.ID, omitted)
		}
	}
	expectedArgs := buildCallArgs(v)
	if len(recordedArgs) != len(expectedArgs) {
		return fmt.Errorf("%s: recorded args key count mismatch: expected %d, got %d (%s)", v.ID, len(expectedArgs), len(recordedArgs), string(req.RawBody))
	}
	for k, wantVal := range expectedArgs {
		gotVal, ok := recordedArgs[k]
		if !ok {
			return fmt.Errorf("%s: missing recorded argument %q", v.ID, k)
		}
		if !fieldEqual(v.Method, k, wantVal, gotVal) {
			return fmt.Errorf("%s: recorded argument %q mismatch: want %s, got %s", v.ID, k, string(wantVal), string(gotVal))
		}
	}
	return nil
}

func verifyRecordedServerResponse(v peer.Vector, ex peer.RecordedExchange) error {
	if v.Expect.Timeout {
		if ex.ResponseStatus != 0 {
			return fmt.Errorf("%s: expected client deadline expiry with no completed HTTP response, but server returned HTTP %d (%s)", v.ID, ex.ResponseStatus, string(ex.ResponseBody))
		}
		return verifyTimeoutDuration(v, ex.Duration, true)
	}
	if ex.ResponseStatus == 0 {
		return fmt.Errorf("%s: server did not return an HTTP response", v.ID)
	}
	if err := wire.ValidateResponseHeaders(ex.ResponseHeaders); err != nil {
		return fmt.Errorf("%s: server response headers: %w", v.ID, err)
	}
	if v.Expect.Outcome == "ok" {
		if ex.ResponseStatus != http.StatusOK {
			return fmt.Errorf("%s: expected server HTTP 200, got %d (%s)", v.ID, ex.ResponseStatus, string(ex.ResponseBody))
		}
		resRaw, err := wire.ValidateSuccessEnvelope(ex.ResponseBody)
		if err != nil {
			return fmt.Errorf("%s: server 200 success envelope: %w (%s)", v.ID, err, string(ex.ResponseBody))
		}
		if !resultEqual(v.Method, v.Expect.Result, resRaw) {
			return fmt.Errorf("%s: server result mismatch\nwant: %s\ngot:  %s", v.ID, string(v.Expect.Result), string(resRaw))
		}
		return nil
	}

	// Expected error outcome.
	switch v.Expect.Category {
	case "remote":
		if ex.ResponseStatus != http.StatusOK {
			return fmt.Errorf("%s: expected server HTTP 200 for remote error, got %d (%s)", v.ID, ex.ResponseStatus, string(ex.ResponseBody))
		}
	case "auth":
		if ex.ResponseStatus != http.StatusUnauthorized {
			return fmt.Errorf("%s: expected server HTTP 401 for auth error, got %d (%s)", v.ID, ex.ResponseStatus, string(ex.ResponseBody))
		}
	case "contract":
		if ex.ResponseStatus != http.StatusBadRequest && ex.ResponseStatus != http.StatusNotFound && ex.ResponseStatus != http.StatusRequestEntityTooLarge {
			return fmt.Errorf("%s: expected server HTTP 400/404/413 for contract error, got %d (%s)", v.ID, ex.ResponseStatus, string(ex.ResponseBody))
		}
	case "transport":
		if ex.ResponseStatus < 300 || ex.ResponseStatus == http.StatusBadRequest || ex.ResponseStatus == http.StatusUnauthorized || ex.ResponseStatus == http.StatusNotFound || ex.ResponseStatus == http.StatusRequestEntityTooLarge {
			return fmt.Errorf("%s: unexpected server HTTP %d for transport error (%s)", v.ID, ex.ResponseStatus, string(ex.ResponseBody))
		}
	}
	if v.Expect.Status != 0 && ex.ResponseStatus != v.Expect.Status {
		return fmt.Errorf("%s: expected server HTTP %d, got %d (%s)", v.ID, v.Expect.Status, ex.ResponseStatus, string(ex.ResponseBody))
	}
	code, msg, details, err := wire.ValidateErrorEnvelope(ex.ResponseBody)
	if err != nil {
		return fmt.Errorf("%s: server %d error envelope: %w (%s)", v.ID, ex.ResponseStatus, err, string(ex.ResponseBody))
	}
	if v.Expect.Code != "" && code != v.Expect.Code {
		return fmt.Errorf("%s: server error.code mismatch: want %q, got %q", v.ID, v.Expect.Code, code)
	}
	if v.Expect.Message != "" && msg != v.Expect.Message {
		return fmt.Errorf("%s: server error.message mismatch: want %q, got %q", v.ID, v.Expect.Message, msg)
	}
	if expectDetailsOmitted(v) {
		if len(details) > 0 {
			return fmt.Errorf("%s: expected server error.details to be omitted on the wire, got %s", v.ID, string(details))
		}
	} else if len(v.Expect.Details) > 0 {
		if len(details) == 0 || !jsonEqual(v.Expect.Details, details) {
			return fmt.Errorf("%s: server error.details mismatch\nwant: %s\ngot:  %s", v.ID, string(v.Expect.Details), string(details))
		}
	}
	return nil
}

func verifyDownstreamRequests(sharedToken string, callVectors []peer.Vector, downstreamRec *peer.RequestRecorder) error {
	var expected []peer.Vector
	for _, v := range callVectors {
		if v.RequiresForwardPeer && v.PeerFault == nil {
			expected = append(expected, v)
		}
	}
	recorded := downstreamRec.Recorded()
	if len(recorded) != len(expected) {
		return fmt.Errorf("downstream peer received %d request(s), expected %d", len(recorded), len(expected))
	}
	for i, v := range expected {
		req := recorded[i]
		if req.Method != http.MethodPost {
			return fmt.Errorf("%s: downstream expected POST, got %q", v.ID, req.Method)
		}
		mt, _, err := mime.ParseMediaType(req.Headers.Get("Content-Type"))
		if err != nil || mt != "application/json" {
			return fmt.Errorf("%s: downstream expected Content-Type application/json, got %q", v.ID, req.Headers.Get("Content-Type"))
		}
		expectedPath := wire.PathPrefix + peer.InterfaceName + "/echo_trace"
		if req.Path != expectedPath {
			return fmt.Errorf("%s: downstream expected path %q, got %q", v.ID, expectedPath, req.Path)
		}
		if req.Headers.Get(wire.HeaderWireVersion) != wire.Version {
			return fmt.Errorf("%s: downstream missing %s=%s", v.ID, wire.HeaderWireVersion, wire.Version)
		}
		if req.Headers.Get(wire.HeaderInterface) != peer.InterfaceName {
			return fmt.Errorf("%s: downstream expected %s=%s, got %q", v.ID, wire.HeaderInterface, peer.InterfaceName, req.Headers.Get(wire.HeaderInterface))
		}
		if sharedToken != "" && req.Headers.Get(wire.HeaderAuthorization) != "Bearer "+sharedToken {
			return fmt.Errorf("%s: downstream unexpected Authorization header %q", v.ID, req.Headers.Get(wire.HeaderAuthorization))
		}
		if v.Trace != nil {
			if req.Headers.Get(wire.HeaderTraceparent) != v.Trace.Traceparent {
				return fmt.Errorf("%s: downstream expected traceparent %q, got %q", v.ID, v.Trace.Traceparent, req.Headers.Get(wire.HeaderTraceparent))
			}
			if req.Headers.Get(wire.HeaderTracestate) != v.Trace.Tracestate {
				return fmt.Errorf("%s: downstream expected tracestate %q, got %q", v.ID, v.Trace.Tracestate, req.Headers.Get(wire.HeaderTracestate))
			}
		}
		downArgs, err := wire.DecodeEnvelopeArgs(req.RawBody)
		if err != nil {
			return fmt.Errorf("%s: downstream body invalid Wire 2 envelope: %w", v.ID, err)
		}
		for k := range downArgs {
			if k != "forward" && k != "text" {
				return fmt.Errorf("%s: downstream unexpected argument %q", v.ID, k)
			}
		}
		if fwdRaw, hasFwd := downArgs["forward"]; hasFwd {
			if !jsonEqual(fwdRaw, json.RawMessage("false")) {
				return fmt.Errorf("%s: downstream expected forward=false, got %s", v.ID, string(fwdRaw))
			}
		}
		upstreamArgs := buildCallArgs(v)
		expectedTextRaw := json.RawMessage(`""`)
		if rawText, ok := upstreamArgs["text"]; ok {
			expectedTextRaw = rawText
		}
		var expectedText string
		_ = json.Unmarshal(expectedTextRaw, &expectedText)
		if gotTextRaw, hasText := downArgs["text"]; hasText {
			if !jsonEqual(gotTextRaw, expectedTextRaw) {
				return fmt.Errorf("%s: downstream expected text=%s, got %s", v.ID, string(expectedTextRaw), string(gotTextRaw))
			}
		} else if expectedText != "" {
			return fmt.Errorf("%s: downstream missing required text argument %s", v.ID, string(expectedTextRaw))
		}
	}
	return nil
}

func expectDetailsOmitted(v peer.Vector) bool {
	return len(v.Expect.Details) > 0 && bytes.Equal(bytes.TrimSpace(v.Expect.Details), []byte("null"))
}

func verifyTimeoutDuration(v peer.Vector, elapsed time.Duration, serverSide bool) error {
	deadline := time.Duration(v.TimeoutMS) * time.Millisecond
	lower := deadline * 3 / 4
	if serverSide {
		lower = deadline * 3 / 5
	}
	upper := deadline * 7 / 4
	if deadline < 40*time.Millisecond {
		floor := deadline + 30*time.Millisecond
		if cap2x := deadline * 2; floor > cap2x {
			floor = cap2x
		}
		if floor > upper {
			upper = floor
		}
	}
	if rawDelay, ok := v.Args["delay_ms"]; ok {
		var delayMS int
		if err := json.Unmarshal(rawDelay, &delayMS); err == nil && delayMS > v.TimeoutMS {
			delay := time.Duration(delayMS) * time.Millisecond
			capUpper := delay - 20*time.Millisecond
			if capUpper <= deadline {
				capUpper = delay
			}
			if capUpper < upper {
				upper = capUpper
			}
		}
	}
	if elapsed < lower || elapsed > upper {
		return fmt.Errorf("%s: timeout call elapsed %s outside expected window [%s, %s] for timeout_ms=%d", v.ID, elapsed, lower, upper, v.TimeoutMS)
	}
	return nil
}

func selectCallVectors(suite *peer.VectorSuite, skipFaults, skipForward bool) []peer.Vector {
	var out []peer.Vector
	for _, v := range suite.Vectors {
		if v.Kind != "call" {
			continue
		}
		if skipFaults && v.PeerFault != nil {
			continue
		}
		if skipForward && v.RequiresForwardPeer {
			continue
		}
		out = append(out, v)
	}
	return out
}

func buildCallArgs(v peer.Vector) map[string]json.RawMessage {
	omit := make(map[string]struct{}, len(v.OmitArgs))
	for _, k := range v.OmitArgs {
		omit[k] = struct{}{}
	}
	out := make(map[string]json.RawMessage, len(v.Args))
	for k, val := range v.Args {
		if _, skip := omit[k]; !skip {
			out[k] = val
		}
	}
	return out
}

func outcomeFromResult(id string, res json.RawMessage, err error) peer.DriverOutcome {
	if err == nil {
		return peer.DriverOutcome{ID: id, Outcome: "ok", Result: res}
	}
	var rem *wire.RemoteError
	if errors.As(err, &rem) {
		return peer.DriverOutcome{ID: id, Outcome: "error", Category: "remote", Status: http.StatusOK, Code: rem.Code, Message: rem.Message, Details: rem.Details}
	}
	var authErr *wire.AuthError
	if errors.As(err, &authErr) {
		return peer.DriverOutcome{ID: id, Outcome: "error", Category: "auth", Status: authErr.Status, Code: authErr.Code, Message: authErr.Message}
	}
	var conErr *wire.ContractError
	if errors.As(err, &conErr) {
		return peer.DriverOutcome{ID: id, Outcome: "error", Category: "contract", Status: conErr.Status, Code: conErr.Code, Message: conErr.Message}
	}
	var trErr *wire.TransportError
	if errors.As(err, &trErr) {
		return peer.DriverOutcome{ID: id, Outcome: "error", Category: "transport", Status: trErr.Status, Code: trErr.Code, Message: trErr.Message}
	}
	return peer.DriverOutcome{ID: id, Outcome: "error", Category: "transport", Message: err.Error()}
}

func assertOutcome(v peer.Vector, got peer.DriverOutcome) error {
	if got.Outcome != v.Expect.Outcome {
		return fmt.Errorf("%s: expected outcome %q, got %q (category=%q status=%d code=%q msg=%q)",
			v.ID, v.Expect.Outcome, got.Outcome, got.Category, got.Status, got.Code, got.Message)
	}
	if v.Expect.Outcome == "ok" {
		if !resultEqual(v.Method, v.Expect.Result, got.Result) {
			return fmt.Errorf("%s: result mismatch\nwant: %s\ngot:  %s", v.ID, string(v.Expect.Result), string(got.Result))
		}
		return nil
	}
	if v.Expect.Category != "" && got.Category != v.Expect.Category {
		return fmt.Errorf("%s: expected error category %q, got %q", v.ID, v.Expect.Category, got.Category)
	}
	if v.Expect.Timeout && got.Status != 0 {
		return fmt.Errorf("%s: expected deadline timeout with status 0, got HTTP status %d (code=%q msg=%q)", v.ID, got.Status, got.Code, got.Message)
	}
	if v.Expect.Status != 0 && got.Status != v.Expect.Status {
		return fmt.Errorf("%s: expected status %d, got %d", v.ID, v.Expect.Status, got.Status)
	}
	if v.Expect.Code != "" && got.Code != v.Expect.Code {
		return fmt.Errorf("%s: expected code %q, got %q", v.ID, v.Expect.Code, got.Code)
	}
	if v.Expect.Message != "" && got.Message != v.Expect.Message {
		return fmt.Errorf("%s: expected message %q, got %q", v.ID, v.Expect.Message, got.Message)
	}
	if expectDetailsOmitted(v) {
		trimmed := bytes.TrimSpace(got.Details)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			return fmt.Errorf("%s: expected error details to be absent or null, got %s", v.ID, string(trimmed))
		}
	} else if len(v.Expect.Details) > 0 {
		if len(bytes.TrimSpace(got.Details)) == 0 || !jsonEqual(v.Expect.Details, got.Details) {
			return fmt.Errorf("%s: details mismatch\nwant: %s\ngot:  %s", v.ID, string(v.Expect.Details), string(got.Details))
		}
	}
	return nil
}

// The Conformance interface uses the same integer fields in arguments and
// echoed records. Number fields such as echo_scalars.f accept any finite spelling.
func fieldEqual(method, field string, want, got json.RawMessage) bool {
	switch {
	case method == "echo_scalars" && field == "f":
		a, errA := wire.ParseFiniteFloat(want)
		b, errB := wire.ParseFiniteFloat(got)
		return errA == nil && errB == nil && a == b
	case method == "echo_scalars" && field == "n",
		method == "echo_optional" && field == "count",
		method == "async_echo" && field == "delay_ms":
		return integerEqual(want, got)
	case method == "echo_collections" && field == "counts":
		return objectEqual(want, got, func(_ string, a, b json.RawMessage) bool {
			return integerEqual(a, b)
		})
	}
	return jsonEqual(want, got)
}

func integerEqual(a, b json.RawMessage) bool {
	x, errA := wire.ParseSafeInt(a)
	y, errB := wire.ParseSafeInt(b)
	return errA == nil && errB == nil && x == y
}

func resultEqual(method string, want, got json.RawMessage) bool {
	switch method {
	case "echo_scalars", "echo_optional", "echo_collections":
		return objectEqual(want, got, func(field string, a, b json.RawMessage) bool {
			return fieldEqual(method, field, a, b)
		})
	}
	return jsonEqual(want, got)
}

func objectEqual(want, got json.RawMessage, equal func(string, json.RawMessage, json.RawMessage) bool) bool {
	var expected, actual map[string]json.RawMessage
	if json.Unmarshal(want, &expected) != nil || expected == nil ||
		json.Unmarshal(got, &actual) != nil || actual == nil || len(expected) != len(actual) {
		return false
	}
	for field, raw := range expected {
		if value, ok := actual[field]; !ok || !equal(field, raw, value) {
			return false
		}
	}
	return true
}

func jsonEqual(a, b json.RawMessage) bool {
	var va, vb any
	decA := json.NewDecoder(bytes.NewReader(a))
	decA.UseNumber()
	decB := json.NewDecoder(bytes.NewReader(b))
	decB.UseNumber()
	if err := decA.Decode(&va); err != nil {
		return false
	}
	var trail any
	if err := decA.Decode(&trail); err != io.EOF {
		return false
	}
	if err := decB.Decode(&vb); err != nil {
		return false
	}
	if err := decB.Decode(&trail); err != io.EOF {
		return false
	}
	return jsonValuesEqual(va, vb)
}

func jsonValuesEqual(a, b any) bool {
	switch xa := a.(type) {
	case nil:
		return b == nil
	case bool:
		xb, ok := b.(bool)
		return ok && xa == xb
	case string:
		xb, ok := b.(string)
		return ok && xa == xb
	case json.Number:
		xb, ok := b.(json.Number)
		if !ok {
			return false
		}
		sa, sb := xa.String(), xb.String()
		if !strings.ContainsAny(sa, ".eE") && !strings.ContainsAny(sb, ".eE") {
			ia, errA := strconv.ParseInt(sa, 10, 64)
			ib, errB := strconv.ParseInt(sb, 10, 64)
			if errA == nil && errB == nil {
				return ia == ib
			}
		}
		fa, errA := strconv.ParseFloat(sa, 64)
		fb, errB := strconv.ParseFloat(sb, 64)
		return errA == nil && errB == nil && fa == fb
	case []any:
		xb, ok := b.([]any)
		if !ok || len(xa) != len(xb) {
			return false
		}
		for i := range xa {
			if !jsonValuesEqual(xa[i], xb[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		xb, ok := b.(map[string]any)
		if !ok || len(xa) != len(xb) {
			return false
		}
		for k, va := range xa {
			vb, exists := xb[k]
			if !exists || !jsonValuesEqual(va, vb) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func parseDriverOutcomes(stdout []byte) ([]peer.DriverOutcome, error) {
	var out []peer.DriverOutcome
	sc := bufio.NewScanner(bytes.NewReader(stdout))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var o peer.DriverOutcome
		if err := json.Unmarshal([]byte(line), &o); err != nil {
			return nil, fmt.Errorf("invalid driver JSONL line %q: %w", line, err)
		}
		out = append(out, o)
	}
	return out, sc.Err()
}

func runDriverCommand(cmdStr, targetURL, vectorsPath string, skipFaults, skipForward bool) ([]byte, error) {
	parts := strings.Fields(cmdStr)
	if len(parts) == 0 {
		return nil, errors.New("empty driver command")
	}
	args := append(parts[1:], "--target-url", targetURL, "--vectors", vectorsPath)
	if skipFaults {
		args = append(args, "--skip-faults")
	}
	if skipForward {
		args = append(args, "--skip-forward")
	}
	cmd := exec.Command(parts[0], args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("driver %q failed: %v\nstderr: %s", cmdStr, err, stderr.String())
	}
	return stdout.Bytes(), nil
}

func startSubprocess(cmdStr string, env []string) (*exec.Cmd, error) {
	parts := strings.Fields(cmdStr)
	if len(parts) == 0 {
		return nil, errors.New("empty server command")
	}
	cmd := exec.Command(parts[0], parts[1:]...)
	cmd.Env = env
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

func stopSubprocess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}

func waitHealthy(baseURL string, timeout time.Duration) error {
	return waitHealthyUnless(baseURL, timeout, nil)
}

// waitHealthyUnless is waitHealthy that also gives up once stop is closed (a
// nil stop never is).
func waitHealthyUnless(baseURL string, timeout time.Duration, stop <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if stop != nil {
		go func() {
			select {
			case <-stop:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	for ctx.Err() == nil {
		resp, body, err := doHTTP(ctx, http.MethodGet, baseURL+wire.HealthPath, nil, "")
		if err == nil && ctx.Err() == nil && resp.StatusCode == http.StatusOK &&
			wire.ValidateResponseHeaders(resp.Header) == nil &&
			wire.ValidateReadyHealthEnvelope([]byte(body)) == nil {
			return nil
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return fmt.Errorf("server at %s did not become healthy within %s", baseURL, timeout)
		}
	}
	return fmt.Errorf("server at %s did not become healthy within %s", baseURL, timeout)
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func doHTTP(ctx context.Context, method, url string, headers map[string]string, body string) (*http.Response, string, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := rawHTTPClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp, "", err
	}
	return resp, string(raw), nil
}

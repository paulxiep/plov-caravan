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
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
	"github.com/paulxiep/caravan/conformance/wire/description"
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
	descriptionPath := flag.String("description", "", "Described run: the provider's interface description. Every Wire 2 mode then sends and expects <name>@<version> where the bare run sends and expects the bare name, and runs the described cases of --versions. --startup-cmd then sends it as the interface header of its requests for Conformance. Not for the start-up pair mode alone.")
	callerDescriptionPath := flag.String("caller-description", "", "Described run, --client-cmd and --pair: the description the caller under test speaks for, when it is not --description. Selects that caller's call set.")
	peerDescriptionPath := flag.String("peer-description", "", "Described run: start the in-process Go peers with this description instead of --description (a peer with a wrong identity, which the run must catch).")
	versionsPath := flag.String("versions", "vectors/versions.json", "Path to the described run's cases. Without --description, when given, its bare cases also run against the provider under test (--self-test, --server-url, --server-cmd).")
	typedCaller := flag.Bool("typed-caller", false, "Described run, --client-cmd and --pair: the caller under test is built from its description; also run the calls that need one and assert each remote error's \"declared\".")
	flag.Parse()

	const usage = "usage: runner --vectors <path> [--description <file> [--caller-description <file>] [--versions <path>]] (--self-test | --server-url <url> | --server-cmd <cmd> | --client-cmd <cmd> | --pair <c:cmd=s:cmd>)\n" +
		"       runner --startup-vectors <path> --startup-cmd <cmd> [--description <file>]\n" +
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

	// Pair mode never sends the interface header itself, so a description
	// beside it alone has nothing to apply to.
	if *descriptionPath != "" && *startupCmd == "" && !*selfTest && *serverURL == "" && *serverCmd == "" && *clientCmd == "" && len(pairs) == 0 {
		fmt.Fprintln(os.Stderr, "--description applies to --startup-cmd and the Wire 2 modes, not to the pair mode alone\n"+usage)
		os.Exit(2)
	}

	var failed bool
	if *startupCmd != "" || startupPair {
		// The description is read before any child starts, by the reader of
		// the Wire 2 modes.
		startupIdentity, startupTag := "", ""
		if *descriptionPath != "" && *startupCmd != "" {
			desc, err := peer.LoadDescription(*descriptionPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "FAIL: --description: %v\n", err)
				os.Exit(1)
			}
			startupIdentity = desc.Identity()
			startupTag = ", described " + startupIdentity
		}
		startupSuite, err := LoadStartupSuite(*startupVectors)
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL: load start-up vectors %s: %v\n", *startupVectors, err)
			os.Exit(1)
		}
		if *startupCmd != "" {
			if err := runStartupProcessCases(startupSuite, *startupCmd, *startupWait, startupIdentity); err != nil {
				fmt.Fprintf(os.Stderr, "FAIL [startup-cmd%s]: %v\n", startupTag, err)
				failed = true
			} else {
				fmt.Printf("PASS [startup-cmd%s]\n", startupTag)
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

	// The described run (--description), or the bare run with the bare cases
	// of an explicitly given --versions.
	var d *describedRun
	var bareCases []ProviderCase
	versionsGiven := false
	flag.Visit(func(f *flag.Flag) { versionsGiven = versionsGiven || f.Name == "versions" })
	if *descriptionPath != "" {
		d, err = loadDescribedRun(suite, *vectorsPath, *versionsPath, *descriptionPath, *callerDescriptionPath, *peerDescriptionPath, *typedCaller)
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL: described run: %v\n", err)
			os.Exit(1)
		}
	} else if *callerDescriptionPath != "" || *peerDescriptionPath != "" || *typedCaller {
		fmt.Fprintln(os.Stderr, "--caller-description, --peer-description and --typed-caller need --description\n"+usage)
		os.Exit(2)
	} else if versionsGiven {
		versions, err := LoadVersionSuite(*versionsPath)
		if err == nil {
			err = versions.checkAgainst(suite)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL: load versions %s: %v\n", *versionsPath, err)
			os.Exit(1)
		}
		bareCases = versions.Bare
	}

	// A described run names its caller and provider in each result line.
	tag := ""
	if d != nil {
		tag = ", described " + d.caller.Identity() + " calling " + d.provider.Identity()
	}
	if *selfTest && d != nil {
		if err := runDescribedSelfTest(suite, d); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [self-test, described %s]: %v\n", d.provider.Identity(), err)
			failed = true
		} else {
			fmt.Printf("PASS [self-test, described %s]\n", d.provider.Identity())
		}
	} else if *selfTest {
		if err := runSelfTest(suite, *vectorsPath, bareCases); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [self-test]: %v\n", err)
			failed = true
		} else {
			fmt.Println("PASS [self-test]")
		}
	}
	if *serverURL != "" {
		if err := runServerURL(suite, *serverURL, d, bareCases); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [server-url %s%s]: %v\n", *serverURL, tag, err)
			failed = true
		} else {
			fmt.Printf("PASS [server-url %s%s]\n", *serverURL, tag)
		}
	}
	if *serverCmd != "" {
		if err := runServerCmd(suite, *serverCmd, *startupTimeout, d, bareCases); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [server-cmd%s]: %v\n", tag, err)
			failed = true
		} else {
			fmt.Printf("PASS [server-cmd%s]\n", tag)
		}
	}
	if *clientCmd != "" {
		if err := runClientCmd(suite, *vectorsPath, *clientCmd, d); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [client-cmd%s]: %v\n", tag, err)
			failed = true
		} else {
			fmt.Printf("PASS [client-cmd%s]\n", tag)
		}
	}
	for _, spec := range pairs {
		if err := runPair(suite, *vectorsPath, spec, *startupTimeout, d); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [pair %s%s]: %v\n", spec, tag, err)
			failed = true
		} else {
			fmt.Printf("PASS [pair %s%s]\n", spec, tag)
		}
	}
	if failed {
		os.Exit(1)
	}
}

func runSelfTest(suite *peer.VectorSuite, vectorsPath string, bareCases []ProviderCase) error {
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
	if err := runServerVectors(suite, upstreamTS.URL, true, downstreamRec, nil); err != nil {
		return fmt.Errorf("server checks: %w", err)
	}
	if err := runProviderCases(bareCases, upstreamTS.URL, suite.SharedToken, nil); err != nil {
		return fmt.Errorf("bare cases: %w", err)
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
	redirectRec := peer.NewRequestRecorder(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	redirectTS := httptest.NewServer(redirectRec)
	defer redirectTS.Close()

	faultPeer := peer.NewFaultPeer(upstreamSrv, callVectors)
	faultPeer.SetRedirectTargetURL(redirectTS.URL + "/target")
	faultTS := httptest.NewServer(faultPeer)
	defer faultTS.Close()

	var out bytes.Buffer
	if err := peer.RunGoClientDriver(faultTS.URL, vectorsPath, false, false, &out); err != nil {
		return fmt.Errorf("go client driver: %w", err)
	}
	if err := verifyClientRun(suite, asCalls(callVectors), faultPeer, redirectRec, out.Bytes(), peer.InterfaceName, nil, nil); err != nil {
		return err
	}
	return verifyDownstreamRequests(suite.SharedToken, callVectors, downstreamRec)
}

// runServerURL runs the server vectors against a running provider, and the
// described cases (described run) or the bare cases (bare run with --versions).
func runServerURL(suite *peer.VectorSuite, baseURL string, d *describedRun, bareCases []ProviderCase) error {
	if err := runServerVectors(suite, baseURL, false, nil, d); err != nil {
		return err
	}
	return runCases(suite, baseURL, d, bareCases)
}

func runCases(suite *peer.VectorSuite, baseURL string, d *describedRun, bareCases []ProviderCase) error {
	if d != nil {
		if err := runProviderCases(d.versions.Described, baseURL, suite.SharedToken, d); err != nil {
			return fmt.Errorf("described cases: %w", err)
		}
		return nil
	}
	if err := runProviderCases(bareCases, baseURL, suite.SharedToken, nil); err != nil {
		return fmt.Errorf("bare cases: %w", err)
	}
	return nil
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

// runServerVectors runs the bare suite against a provider. In the described
// run (d non-nil) it sends the provider's identity where a vector sends the
// bare name, skips the vector a described case replaces, and applies the
// identity rule to every interface-mismatch answer.
func runServerVectors(suite *peer.VectorSuite, baseURL string, hasForwardPeer bool, downstreamRec *peer.RequestRecorder, d *describedRun) error {
	var invalidKnownBody, invalidUnknownBody string
	var executed int
	var forwardedVectors []peer.Vector

	for _, v := range suite.Vectors {
		if d.skips(v.ID) {
			continue
		}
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
				if v.Expect.Code != nil && code != *v.Expect.Code {
					return fmt.Errorf("%s: expected health error.code %q, got %q", v.ID, *v.Expect.Code, code)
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
			headers := d.rewriteHeaders(v.Headers)
			resp, body, err := doHTTP(probeCtx, v.HTTPMethod, strings.TrimRight(baseURL, "/")+v.Path, headers, reqBody)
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
				if len(v.Expect.Result) > 0 && !d.resultEqual(method, v.Expect.Result, resRaw) {
					return fmt.Errorf("%s: result mismatch\nwant: %s\ngot:  %s", v.ID, string(v.Expect.Result), string(resRaw))
				}
			} else {
				code, msg, details, err := wire.ValidateErrorEnvelope([]byte(body))
				if err != nil {
					return fmt.Errorf("%s: invalid error envelope (%s): %w", v.ID, body, err)
				}
				if v.Expect.Code == nil || code != *v.Expect.Code {
					wantCode := ""
					if v.Expect.Code != nil {
						wantCode = *v.Expect.Code
					}
					return fmt.Errorf("%s: expected error.code %q, got %q (%s)", v.ID, wantCode, code, body)
				}
				if v.Expect.Message != nil && msg != *v.Expect.Message {
					return fmt.Errorf("%s: expected error.message %q, got %q (%s)", v.ID, *v.Expect.Message, msg, body)
				}
				if err := d.checkRefusal(code, msg, headerValue(headers, wire.HeaderInterface)); err != nil {
					return fmt.Errorf("%s: %w", v.ID, err)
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
			err := client.Call(ctx, peer.InterfaceName, d.callerHeader(), v.Method, args, &res)
			elapsed := time.Since(start)
			if err := verifyRecordedServerResponseWith(v, capRT.exchange, d); err != nil {
				return err
			}
			outcome := outcomeFromResult(v.ID, res, err)
			if capRT.exchange.ResponseStatus != 0 && capRT.exchange.ResponseStatus != http.StatusOK && len(v.Expect.Details) > 0 && !expectDetailsOmitted(v) {
				if _, _, wireDetails, werr := wire.ValidateErrorEnvelope(capRT.exchange.ResponseBody); werr == nil {
					outcome.Details = wireDetails
				}
			}
			if err := d.assertOutcome(resolvedCall{Vector: v}, outcome, d.callerHeader()); err != nil {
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
		if err := verifyDownstreamRequestsAs(suite.SharedToken, forwardedVectors, downstreamRec, d.onwardHeader()); err != nil {
			return err
		}
	}
	return nil
}

// headerValue returns a header from a vector's header map, by case-insensitive name.
func headerValue(h map[string]string, name string) string {
	for k, v := range h {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func runServerCmd(suite *peer.VectorSuite, cmdStr string, startupTimeout time.Duration, d *describedRun, bareCases []ProviderCase) error {
	// Provide a downstream Go peer so the server under test can pass 2-hop trace forwarding.
	downstreamSrv, err := peer.NewDescribedConformanceServer(wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  suite.SharedToken,
		MaxBodyBytes: suite.MaxBodyBytes,
	}, nil, d.peerDescription())
	if err != nil {
		return fmt.Errorf("create downstream server: %w", err)
	}
	downstreamRec := peer.NewRequestRecorder(downstreamSrv)
	downstreamTS := httptest.NewServer(downstreamRec)
	defer downstreamTS.Close()

	port, release, err := reservePort()
	if err != nil {
		return err
	}
	// Deferred before the server's stop, so it runs after the server is gone.
	defer release()
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	srv, err := startSubprocess(cmdStr, append(os.Environ(),
		fmt.Sprintf("PORT=%d", port),
		fmt.Sprintf("CARAVAN_RPC_BIND_ADDR=127.0.0.1:%d", port),
		"CARAVAN_RPC_SHARED_SECRET="+suite.SharedToken,
		fmt.Sprintf("CARAVAN_RPC_MAX_BODY_BYTES=%d", suite.MaxBodyBytes),
		"CARAVAN_CONFORMANCE_DOWNSTREAM_URL="+downstreamTS.URL,
	), startupTimeout)
	if err != nil {
		return err
	}
	defer srv.stop()

	if err := srv.waitReady(port, baseURL, startupTimeout); err != nil {
		return err
	}
	if err := runServerVectors(suite, baseURL, true, downstreamRec, d); err != nil {
		return err
	}
	if err := runCases(suite, baseURL, d, bareCases); err != nil {
		return err
	}
	return stillRunning("server", srv.exited, srv.status)
}

func runClientCmd(suite *peer.VectorSuite, vectorsPath, cmdStr string, d *describedRun) error {
	upstreamSrv, upstreamTS, downstreamRec, downstreamTS, err := newPeerPair(suite, d.peerDescription())
	if err != nil {
		return err
	}
	upstreamTS.Close() // the driver reaches the upstream peer through the fault peer only
	defer downstreamTS.Close()

	calls := asCalls(selectCallVectors(suite, false, false))
	callerHeader, onwardHeader := peer.InterfaceName, peer.InterfaceName
	if d != nil {
		dir, err := os.MkdirTemp("", "caravan-described-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		var set *CallerSet
		if set, calls, vectorsPath, err = d.callerCalls(suite, dir, false); err != nil {
			return err
		}
		callerHeader, onwardHeader = set.Hops.Request, set.Hops.Onward
	}
	if len(calls) == 0 {
		return errors.New("vector suite contains no call vectors")
	}
	redirectRec := peer.NewRequestRecorder(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	redirectTS := httptest.NewServer(redirectRec)
	defer redirectTS.Close()

	faultPeer := peer.NewFaultPeer(upstreamSrv, vectorsOf(calls))
	faultPeer.SetRedirectTargetURL(redirectTS.URL + "/target")
	faultTS := httptest.NewServer(faultPeer)
	defer faultTS.Close()

	stdout, err := runDriverCommand(cmdStr, faultTS.URL, vectorsPath, false, false)
	if err != nil {
		return err
	}
	if err := verifyClientRun(suite, calls, faultPeer, redirectRec, stdout, callerHeader, d, d.callerDescription()); err != nil {
		return err
	}
	return verifyDownstreamRequestsAs(suite.SharedToken, vectorsOf(calls), downstreamRec, onwardHeader)
}

func runPair(suite *peer.VectorSuite, vectorsPath, spec string, startupTimeout time.Duration, d *describedRun) error {
	left, right, ok := strings.Cut(spec, "=")
	if !ok {
		return fmt.Errorf("invalid --pair %q: expected client-name:client-cmd=server-name:server-cmd", spec)
	}
	_, clientCmdStr, okL := strings.Cut(left, ":")
	_, serverCmdStr, okR := strings.Cut(right, ":")
	if !okL || !okR || clientCmdStr == "" || serverCmdStr == "" {
		return fmt.Errorf("invalid --pair %q: expected client-name:client-cmd=server-name:server-cmd", spec)
	}

	downstreamSrv, err := peer.NewDescribedConformanceServer(wire.ServerConfig{
		AuthMode:     wire.AuthBearer,
		SharedToken:  suite.SharedToken,
		MaxBodyBytes: suite.MaxBodyBytes,
	}, nil, d.peerDescription())
	if err != nil {
		return fmt.Errorf("create downstream server: %w", err)
	}
	downstreamRec := peer.NewRequestRecorder(downstreamSrv)
	downstreamTS := httptest.NewServer(downstreamRec)
	defer downstreamTS.Close()

	calls := asCalls(selectCallVectors(suite, true, false))
	callerHeader, onwardHeader := peer.InterfaceName, peer.InterfaceName
	if d != nil {
		dir, err := os.MkdirTemp("", "caravan-described-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		var set *CallerSet
		if set, calls, vectorsPath, err = d.callerCalls(suite, dir, true); err != nil {
			return err
		}
		callerHeader, onwardHeader = set.Hops.Request, set.Hops.Onward
	}

	port, release, err := reservePort()
	if err != nil {
		return err
	}
	// Deferred before the server's stop, so it runs after the server is gone.
	defer release()
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	srv, err := startSubprocess(serverCmdStr, append(os.Environ(),
		fmt.Sprintf("PORT=%d", port),
		fmt.Sprintf("CARAVAN_RPC_BIND_ADDR=127.0.0.1:%d", port),
		"CARAVAN_RPC_SHARED_SECRET="+suite.SharedToken,
		fmt.Sprintf("CARAVAN_RPC_MAX_BODY_BYTES=%d", suite.MaxBodyBytes),
		"CARAVAN_CONFORMANCE_DOWNSTREAM_URL="+downstreamTS.URL,
	), startupTimeout)
	if err != nil {
		return err
	}
	defer srv.stop()

	if err := srv.waitReady(port, baseURL, startupTimeout); err != nil {
		return err
	}

	proxy := peer.NewRecordingProxy(baseURL)
	proxyTS := httptest.NewServer(proxy)
	defer proxyTS.Close()

	stdout, err := runDriverCommand(clientCmdStr, proxyTS.URL, vectorsPath, true, false)
	if err != nil {
		return err
	}
	if len(calls) == 0 {
		return errors.New("vector suite contains no non-fault call vectors")
	}
	outcomes, err := parseDriverOutcomes(stdout)
	if err != nil {
		return err
	}
	if len(outcomes) != len(calls) {
		return fmt.Errorf("expected %d driver outcomes, got %d", len(calls), len(outcomes))
	}
	exchanges := proxy.Exchanges()
	if len(exchanges) != len(calls) {
		return fmt.Errorf("pair proxy observed %d RPC request(s) to selected server, expected %d", len(exchanges), len(calls))
	}
	for i, c := range calls {
		v := c.Vector
		if outcomes[i].ID != v.ID {
			return fmt.Errorf("outcome[%d] id mismatch: expected %q, got %q", i, v.ID, outcomes[i].ID)
		}
		if err := d.assertOutcome(c, outcomes[i], callerHeader); err != nil {
			return err
		}
		if err := verifyRecordedCallRequestAs(suite, v, exchanges[i].Request, callerHeader, d.callerDescription()); err != nil {
			return err
		}
		if err := verifyRecordedServerResponseWith(v, exchanges[i], d); err != nil {
			return err
		}
	}
	if err := verifyDownstreamRequestsAs(suite.SharedToken, vectorsOf(calls), downstreamRec, onwardHeader); err != nil {
		return err
	}
	return stillRunning("server", srv.exited, srv.status)
}

// verifyClientRun checks a driver's outcome lines and the requests the fault
// peer recorded, each carrying callerHeader as X-Caravan-Rpc-Interface.
func verifyClientRun(suite *peer.VectorSuite, calls []resolvedCall, fp *peer.FaultPeer, redirectRec *peer.RequestRecorder, stdout []byte, callerHeader string, d *describedRun, argDesc *description.Description) error {
	outcomes, err := parseDriverOutcomes(stdout)
	if err != nil {
		return err
	}
	if len(outcomes) != len(calls) {
		return fmt.Errorf("expected %d driver outcomes, got %d", len(calls), len(outcomes))
	}
	recorded := fp.Recorded()
	if len(recorded) != len(calls) {
		return fmt.Errorf("reference peer received %d HTTP request(s), expected %d (zero retries)", len(recorded), len(calls))
	}
	if redirectRec != nil {
		if hits := redirectRec.Recorded(); len(hits) != 0 {
			return fmt.Errorf("redirect target received %d HTTP request(s), expected 0 (redirects must never be followed)", len(hits))
		}
	}

	for i, c := range calls {
		v := c.Vector
		if outcomes[i].ID != v.ID {
			return fmt.Errorf("outcome[%d] id mismatch: expected %q, got %q", i, v.ID, outcomes[i].ID)
		}
		if err := d.assertOutcome(c, outcomes[i], callerHeader); err != nil {
			return err
		}
		if err := verifyRecordedCallRequestAs(suite, v, recorded[i], callerHeader, argDesc); err != nil {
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
	return verifyRecordedCallRequestAs(suite, v, req, peer.InterfaceName, nil)
}

// verifyRecordedCallRequestAs checks a recorded call request, which must carry
// callerHeader (the caller's actual header) as X-Caravan-Rpc-Interface. In the
// described run argDesc is the caller's description: an omittable struct
// field, at any depth of an argument, compares equal absent and null. A nil
// argDesc is the bare run's comparison.
func verifyRecordedCallRequestAs(suite *peer.VectorSuite, v peer.Vector, req peer.RecordedRequest, callerHeader string, argDesc *description.Description) error {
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
	if req.Headers.Get(wire.HeaderInterface) != callerHeader {
		return fmt.Errorf("%s: expected %s=%s, got %q", v.ID, wire.HeaderInterface, callerHeader, req.Headers.Get(wire.HeaderInterface))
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
		if argDesc != nil {
			wantVal, gotVal = fillOmittableArg(argDesc, v.Method, k, wantVal), fillOmittableArg(argDesc, v.Method, k, gotVal)
		}
		if !fieldEqual(v.Method, k, wantVal, gotVal) {
			return fmt.Errorf("%s: recorded argument %q mismatch: want %s, got %s", v.ID, k, string(wantVal), string(gotVal))
		}
	}
	return nil
}

func verifyRecordedServerResponse(v peer.Vector, ex peer.RecordedExchange) error {
	return verifyRecordedServerResponseWith(v, ex, nil)
}

// verifyRecordedServerResponseWith checks a provider's recorded answer; in
// the described run it compares results as the described run does and applies
// the identity rule to an interface-mismatch answer.
func verifyRecordedServerResponseWith(v peer.Vector, ex peer.RecordedExchange, d *describedRun) error {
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
		if !d.resultEqual(v.Method, v.Expect.Result, resRaw) {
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
	if v.Expect.Code != nil && code != *v.Expect.Code {
		return fmt.Errorf("%s: server error.code mismatch: want %q, got %q", v.ID, *v.Expect.Code, code)
	}
	if v.Expect.Message != nil && msg != *v.Expect.Message {
		return fmt.Errorf("%s: server error.message mismatch: want %q, got %q", v.ID, *v.Expect.Message, msg)
	}
	if v.PeerFault == nil {
		sent := ""
		if ex.Request.Headers != nil {
			sent = ex.Request.Headers.Get(wire.HeaderInterface)
		}
		if err := d.checkRefusal(code, msg, sent); err != nil {
			return fmt.Errorf("%s: %w", v.ID, err)
		}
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
	return verifyDownstreamRequestsAs(sharedToken, callVectors, downstreamRec, peer.InterfaceName)
}

// verifyDownstreamRequestsAs checks the provider's onward echo_trace requests,
// each of which must carry onwardHeader (the provider's own identity in the
// described run) as X-Caravan-Rpc-Interface.
func verifyDownstreamRequestsAs(sharedToken string, callVectors []peer.Vector, downstreamRec *peer.RequestRecorder, onwardHeader string) error {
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
		if req.Headers.Get(wire.HeaderInterface) != onwardHeader {
			return fmt.Errorf("%s: downstream expected %s=%s, got %q", v.ID, wire.HeaderInterface, onwardHeader, req.Headers.Get(wire.HeaderInterface))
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
	if v.Expect.Code != nil && got.Code != *v.Expect.Code {
		return fmt.Errorf("%s: expected code %q, got %q", v.ID, *v.Expect.Code, got.Code)
	}
	if v.Expect.Message != nil && got.Message != *v.Expect.Message {
		return fmt.Errorf("%s: expected message %q, got %q", v.ID, *v.Expect.Message, got.Message)
	}
	if v.Expect.Status != 0 && v.Expect.Status != http.StatusOK && got.Code == "" {
		if n := utf8.RuneCountInString(got.Message); n > 512 {
			return fmt.Errorf("%s: non-200 fallback message length %d exceeds 512 characters", v.ID, n)
		}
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

func decodeStrictString(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", errors.New("must be a JSON string")
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", err
	}
	return s, nil
}

// decodeOutcome reads one line of a driver under the rules of a message, and
// enforces exact per-outcome member names, types, and non-null required fields.
func decodeOutcome(line []byte) (peer.DriverOutcome, error) {
	var o peer.DriverOutcome
	if err := wire.ValidateValueJSON(line); err != nil {
		return o, err
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return o, errors.New("driver outcome line must be a JSON object")
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &members); err != nil {
		return o, err
	}
	rawID, ok := members["id"]
	if !ok {
		return o, errors.New("missing required field \"id\"")
	}
	id, err := decodeStrictString(rawID)
	if err != nil || strings.TrimSpace(id) == "" {
		return o, errors.New("field \"id\" must be a non-empty JSON string")
	}
	o.ID = id

	rawOutcome, ok := members["outcome"]
	if !ok {
		return o, errors.New("missing required field \"outcome\"")
	}
	outcomeStr, err := decodeStrictString(rawOutcome)
	if err != nil {
		return o, fmt.Errorf("outcome: %w", err)
	}
	o.Outcome = outcomeStr

	switch outcomeStr {
	case "ok":
		rawRes, hasRes := members["result"]
		if !hasRes {
			return o, errors.New("ok outcome missing required field \"result\"")
		}
		if len(members) != 3 {
			for k := range members {
				if k != "id" && k != "outcome" && k != "result" {
					return o, fmt.Errorf("unexpected field %q on ok outcome", k)
				}
			}
		}
		o.Result = rawRes
		return o, nil

	case "error":
		for k := range members {
			switch k {
			case "id", "outcome", "category", "status", "code", "message", "details", "declared":
			default:
				return o, fmt.Errorf("unexpected field %q on error outcome", k)
			}
		}
		rawCat, ok := members["category"]
		if !ok {
			return o, errors.New("error outcome missing required field \"category\"")
		}
		cat, err := decodeStrictString(rawCat)
		if err != nil {
			return o, fmt.Errorf("category: %w", err)
		}
		switch cat {
		case "remote", "contract", "auth", "transport":
		default:
			return o, fmt.Errorf("invalid error category %q", cat)
		}
		o.Category = cat

		rawStatus, ok := members["status"]
		if !ok {
			return o, errors.New("error outcome missing required field \"status\"")
		}
		stVal, err := wire.ParseSafeInt(rawStatus)
		if err != nil {
			return o, fmt.Errorf("status: must be a JSON integer: %w", err)
		}
		if stVal != 0 && (stVal < 100 || stVal > 599) {
			return o, fmt.Errorf("status: out of HTTP range (%d)", stVal)
		}
		o.Status = int(stVal)

		rawCode, ok := members["code"]
		if !ok {
			return o, errors.New("error outcome missing required field \"code\"")
		}
		code, err := decodeStrictString(rawCode)
		if err != nil {
			return o, fmt.Errorf("code: %w", err)
		}
		if cat == "remote" && code == "" {
			return o, errors.New("remote error outcome requires non-empty \"code\"")
		}
		o.Code = code

		rawMsg, ok := members["message"]
		if !ok {
			return o, errors.New("error outcome missing required field \"message\"")
		}
		msg, err := decodeStrictString(rawMsg)
		if err != nil {
			return o, fmt.Errorf("message: %w", err)
		}
		o.Message = msg

		if rawDetails, hasDetails := members["details"]; hasDetails {
			dTrim := bytes.TrimSpace(rawDetails)
			if cat != "remote" && !bytes.Equal(dTrim, []byte("null")) {
				return o, fmt.Errorf("non-null \"details\" is only permitted on remote errors, got category %q", cat)
			}
			o.Details = rawDetails
		}

		if rawDecl, hasDecl := members["declared"]; hasDecl {
			if cat != "remote" {
				return o, fmt.Errorf("\"declared\" is only permitted on remote errors, got category %q", cat)
			}
			dTrim := bytes.TrimSpace(rawDecl)
			if !bytes.Equal(dTrim, []byte("true")) && !bytes.Equal(dTrim, []byte("false")) {
				return o, errors.New("\"declared\" must be a JSON boolean")
			}
			b := bytes.Equal(dTrim, []byte("true"))
			o.Declared = &b
		}
		return o, nil

	default:
		return o, fmt.Errorf("invalid outcome %q (expected \"ok\" or \"error\")", outcomeStr)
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
		o, err := decodeOutcome([]byte(line))
		if err != nil {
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

// serverProcess is a server under test the runner started.
type serverProcess struct {
	cmd       *exec.Cmd
	announced *announcement
	exited    chan struct{}
	once      sync.Once
}

// startSubprocess starts the server. Its standard error goes to the runner's,
// and so does each line of its standard output, after the announcement has
// seen it. exited closes once the server has exited and every line it wrote
// has been handed on.
func startSubprocess(cmdStr string, env []string, startupTimeout time.Duration) (*serverProcess, error) {
	parts := strings.Fields(cmdStr)
	if len(parts) == 0 {
		return nil, errors.New("empty server command")
	}
	cmd := exec.Command(parts[0], parts[1:]...)
	cmd.Env = env
	s := &serverProcess{cmd: cmd, announced: newAnnouncement(), exited: make(chan struct{})}
	out := &lineWriter{line: func(line string) {
		s.announced.line(line)
		fmt.Fprintln(os.Stderr, line)
	}}
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	// Bounds Wait when something the server started still holds its output.
	cmd.WaitDelay = startupTimeout
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		_ = cmd.Wait()
		out.flush()
		close(s.exited)
	}()
	return s, nil
}

// lineWriter hands each complete line written to it to line. Only the one
// goroutine exec starts for the output writes to it.
type lineWriter struct {
	buf  []byte
	line func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.line(strings.TrimSuffix(string(w.buf[:i]), "\r"))
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}

// flush hands on a last line that has no newline; call it after Wait.
func (w *lineWriter) flush() {
	if len(w.buf) > 0 {
		w.line(string(w.buf))
		w.buf = nil
	}
}

// status names how the server exited; valid once exited is closed.
func (s *serverProcess) status() string { return s.cmd.ProcessState.String() }

// stop kills the server and waits for it.
func (s *serverProcess) stop() {
	s.once.Do(func() {
		_ = s.cmd.Process.Kill()
		<-s.exited
	})
}

// waitReady waits until the server has announced that it listens on port,
// then until it is healthy at baseURL, within timeout in all; it fails at
// once if the server exits first. Nothing connects to the port before the
// announcement (listening.go).
func (s *serverProcess) waitReady(port int, baseURL string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	if err := s.announced.wait("server", port, deadline, s.exited, s.status); err != nil {
		return err
	}
	if err := waitHealthyUnless(baseURL, time.Until(deadline), s.exited); err != nil {
		select {
		case <-s.exited:
			return fmt.Errorf("server exited (%s) before it was healthy", s.status())
		default:
			return err
		}
	}
	return nil
}

// waitHealthyUnless waits until the server at baseURL answers its health
// check ready, and gives up at the timeout or once stop is closed (a nil stop
// never is). No connection and a whole 503 mean not yet; a broken answer fails
// at once, since a later good one would hide it.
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
		if resp != nil && ctx.Err() == nil {
			answer := httpAnswer{status: resp.StatusCode, header: resp.Header, body: []byte(body), cut: err}
			if err := answer.checkHealth(); err != nil {
				return fmt.Errorf("server at %s, health: %w", baseURL, err)
			}
			if answer.status == http.StatusOK {
				return nil
			}
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return fmt.Errorf("server at %s did not become healthy within %s", baseURL, timeout)
		}
	}
	return fmt.Errorf("server at %s did not become healthy within %s", baseURL, timeout)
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

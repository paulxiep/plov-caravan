package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
	"github.com/paulxiep/caravan/conformance/wire/description"
)

// describedRun is the described run: the provider's description, the
// caller's, the one the in-process Go peer is started with, and
// vectors/versions.json. A nil *describedRun is the bare run.
type describedRun struct {
	provider *description.Description // the identity the provider under test must have
	caller   *description.Description // the identity the caller under test speaks for
	peer     *description.Description // what the in-process Go peers are started with
	versions *VersionSuite
	// suiteRaw and versionsRaw are the two files' bytes, for the call files.
	suiteRaw, versionsRaw []byte
	typed                 bool // the caller under test decodes by its description
}

func loadDescribedRun(suite *peer.VectorSuite, vectorsPath, versionsPath, providerPath, callerPath, peerPath string, typed bool) (*describedRun, error) {
	provider, err := peer.LoadDescription(providerPath)
	if err != nil {
		return nil, fmt.Errorf("--description: %w", err)
	}
	d := &describedRun{provider: provider, caller: provider, peer: provider, typed: typed}
	if callerPath != "" {
		if d.caller, err = peer.LoadDescription(callerPath); err != nil {
			return nil, fmt.Errorf("--caller-description: %w", err)
		}
	}
	if peerPath != "" {
		if d.peer, err = peer.LoadDescription(peerPath); err != nil {
			return nil, fmt.Errorf("--peer-description: %w", err)
		}
	}
	if d.suiteRaw, err = os.ReadFile(vectorsPath); err != nil {
		return nil, err
	}
	if d.versionsRaw, err = os.ReadFile(versionsPath); err != nil {
		return nil, err
	}
	if d.versions, err = ParseVersionSuite(d.versionsRaw); err != nil {
		return nil, fmt.Errorf("versions %s: %w", versionsPath, err)
	}
	if err := d.versions.checkAgainst(suite); err != nil {
		return nil, fmt.Errorf("versions %s: %w", versionsPath, err)
	}
	if got := provider.Version.String(); got != d.versions.Provider {
		return nil, fmt.Errorf("--description is %s, but %s is written for a provider at %s", provider.Identity(), versionsPath, d.versions.Provider)
	}
	return d, nil
}

// callerHeader is what the runner itself sends as a caller: the provider's
// identity in the described run, the bare name otherwise.
func (d *describedRun) callerHeader() string {
	if d == nil {
		return peer.InterfaceName
	}
	return d.provider.Identity()
}

// onwardHeader is what the provider's onward echo_trace request must carry.
func (d *describedRun) onwardHeader() string {
	if d == nil {
		return peer.InterfaceName
	}
	return d.provider.Identity()
}

// callerDescription is the caller's description in the described run, by
// which its recorded arguments are compared; nil in the bare run.
func (d *describedRun) callerDescription() *description.Description {
	if d == nil {
		return nil
	}
	return d.caller
}

func (d *describedRun) peerDescription() *description.Description {
	if d == nil {
		return nil
	}
	return d.peer
}

func (d *describedRun) skips(id string) bool {
	return d != nil && d.versions.replaced()[id]
}

// rewriteHeaders sends the caller's identity where a bare-suite vector sends
// the bare name; every other header, and every other interface value, is kept.
func (d *describedRun) rewriteHeaders(h map[string]string) map[string]string {
	if d == nil {
		return h
	}
	out := make(map[string]string, len(h))
	for k, v := range h {
		if strings.EqualFold(k, wire.HeaderInterface) && v == peer.InterfaceName {
			v = d.callerHeader()
		}
		out[k] = v
	}
	return out
}

// checkRefusal applies to every interface-mismatch answer of a described
// provider: its identity appears exactly once as a token, and the caller's
// full header is not repeated.
func (d *describedRun) checkRefusal(code, message, sentHeader string) error {
	if d == nil || code != wire.CodeInterfaceMismatch {
		return nil
	}
	return checkIdentityInRefusal(message, d.provider.Identity(), sentHeader)
}

// checkIdentityInRefusal is the identity rule of a Step 5 refusal (wire-v2.md
// §4): identity appears in message exactly once as a token, and the caller's
// header value, whatever it is (the bare name included), is not repeated.
func checkIdentityInRefusal(message, identity, sentHeader string) error {
	if n := identityTokenCount(message, identity); n != 1 {
		return fmt.Errorf("interface-mismatch message %q names the provider identity %s %d time(s) as a token, expected exactly once", message, identity, n)
	}
	if sentHeader != "" {
		// An echo is the caller's complete header value as a token of its own,
		// not a piece of a longer word, name or version in the prose. The
		// provider's identity is taken out first, so a bare name is not found
		// inside it.
		rest := removeToken(message, identity)
		if tokenIndex(rest, sentHeader, 0) >= 0 {
			return fmt.Errorf("interface-mismatch message %q repeats the caller's header %q", message, sentHeader)
		}
	}
	return nil
}

// removeToken returns s without its first occurrence of tok that is a token
// of its own, so an echoed header that merely contains tok is left whole.
func removeToken(s, tok string) string {
	if at := tokenIndex(s, tok, 0); at >= 0 {
		return s[:at] + " " + s[at+len(tok):]
	}
	return s
}

// tokenIndex is the offset of the first occurrence of tok in s, at or after
// from, bounded on both sides by the start or end of s or a character outside
// inIdentity, or -1.
func tokenIndex(s, tok string, from int) int {
	for i := from; tok != "" && i < len(s); {
		j := strings.Index(s[i:], tok)
		if j < 0 {
			break
		}
		at, end := i+j, i+j+len(tok)
		if (at == 0 || !inIdentity(s[at-1])) && (end == len(s) || !inIdentity(s[end])) {
			return at
		}
		i = at + 1
	}
	return -1
}

// inIdentity reports whether b can belong to an identity: a letter, a digit,
// "@", ".", "_", "-" or "+".
func inIdentity(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' ||
		b == '@' || b == '.' || b == '_' || b == '-' || b == '+'
}

// identityTokenCount counts occurrences of identity in s that are not part of
// a longer name or version: each is bounded on both sides by the start or end
// of s or a character that cannot belong to an identity (a letter, a digit,
// "@", ".", "_", "-" or "+").
func identityTokenCount(s, identity string) int {
	n := 0
	for at := tokenIndex(s, identity, 0); at >= 0; at = tokenIndex(s, identity, at+1) {
		n++
	}
	return n
}

// resultEqual compares results as the bare run does, after filling every
// omittable struct field left out with null on both sides: absent and null are
// the same on the wire (wire/interface.md §5).
func (d *describedRun) resultEqual(method string, want, got json.RawMessage) bool {
	if d == nil {
		return resultEqual(method, want, got)
	}
	if m, ok := d.provider.Method(method); ok && m.Result != nil {
		want = fillOmittable(d.provider, *m.Result, want)
		got = fillOmittable(d.provider, *m.Result, got)
	}
	return resultEqual(method, want, got)
}

// fillOmittable returns raw with each omittable field of each struct of type
// t that is absent written as null. Values that do not have t's shape are
// returned unchanged, to fail the comparison that follows.
func fillOmittable(d *description.Description, t description.Type, raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return raw
	}
	switch t.Kind {
	case description.List:
		var elems []json.RawMessage
		if json.Unmarshal(trimmed, &elems) != nil || t.Elem == nil {
			return raw
		}
		for i := range elems {
			elems[i] = fillOmittable(d, *t.Elem, elems[i])
		}
		return mustMarshal(raw, elems)
	case description.Map:
		var vals map[string]json.RawMessage
		if json.Unmarshal(trimmed, &vals) != nil || t.Elem == nil {
			return raw
		}
		for k := range vals {
			vals[k] = fillOmittable(d, *t.Elem, vals[k])
		}
		return mustMarshal(raw, vals)
	case description.Ref:
		named, ok := d.Type(t.Ref)
		if !ok || named.Kind != description.Struct {
			return raw
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(trimmed, &fields) != nil || fields == nil {
			return raw
		}
		for _, f := range named.Fields {
			v, present := fields[f.Name]
			switch {
			case !present && !f.Required:
				fields[f.Name] = json.RawMessage("null")
			case present:
				fields[f.Name] = fillOmittable(d, f.Type, v)
			}
		}
		return mustMarshal(raw, fields)
	}
	return raw
}

// fillOmittableArg is fillOmittable for an argument of a method, by the type
// of its parameter in d; an unknown method or parameter is returned unchanged.
func fillOmittableArg(d *description.Description, method, param string, raw json.RawMessage) json.RawMessage {
	m, ok := d.Method(method)
	if !ok {
		return raw
	}
	for _, p := range m.Params {
		if p.Name == param {
			return fillOmittable(d, p.Schema, raw)
		}
	}
	return raw
}

func mustMarshal(orig json.RawMessage, v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return orig
	}
	return b
}

// assertOutcome is the bare run's outcome check with the described run's
// result comparison, the identity rule on a provider's refusal and, for a
// caller built from its description, the declared-error field.
func (d *describedRun) assertOutcome(c resolvedCall, got peer.DriverOutcome, sentHeader string) error {
	v := c.Vector
	if d != nil && v.Expect.Outcome == "ok" && got.Outcome == "ok" {
		if !d.resultEqual(v.Method, v.Expect.Result, got.Result) {
			return fmt.Errorf("%s: result mismatch\nwant: %s\ngot:  %s", v.ID, string(v.Expect.Result), string(got.Result))
		}
	} else if err := assertOutcome(v, got); err != nil {
		return err
	}
	if d == nil {
		return nil
	}
	if v.PeerFault == nil {
		if err := d.checkRefusal(got.Code, got.Message, sentHeader); err != nil {
			return fmt.Errorf("%s: %w", v.ID, err)
		}
	}
	if d.typed && c.Declared != nil {
		if got.Declared == nil {
			return fmt.Errorf("%s: a caller built from its description reports \"declared\" on a remote error; the outcome line has none", v.ID)
		}
		if *got.Declared != *c.Declared {
			return fmt.Errorf("%s: expected declared=%v (the %s), got declared=%v", v.ID, *c.Declared, map[bool]string{true: "declared error", false: "generic remote error"}[*c.Declared], *got.Declared)
		}
	}
	return nil
}

// runProviderCases sends each case to the provider at baseURL and checks its
// answer. identity is the described provider's, or "" for a bare provider.
func runProviderCases(cases []ProviderCase, baseURL, token string, d *describedRun) error {
	for _, c := range cases {
		headers := map[string]string{
			"Content-Type":         "application/json",
			wire.HeaderWireVersion: wire.Version,
		}
		if token != "" {
			headers[wire.HeaderAuthorization] = "Bearer " + token
		}
		sent := ""
		if c.Header != nil {
			sent = *c.Header
			headers[wire.HeaderInterface] = sent
		}
		var body string
		if c.Args != nil {
			b, err := json.Marshal(map[string]any{"args": c.Args})
			if err != nil {
				return fmt.Errorf("%s: %w", c.ID, err)
			}
			body = string(b)
		} else {
			body = `{"args":{"pad":"` + strings.Repeat("a", c.RepeatBodyBytes) + `"}}`
		}
		ctx, cancel := context.WithTimeout(context.Background(), wire.DefaultClientTimeout)
		resp, respBody, err := doHTTP(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+wire.PathPrefix+peer.InterfaceName+"/"+c.Method, headers, body)
		cancel()
		if err != nil {
			return fmt.Errorf("%s: %w", c.ID, err)
		}
		if resp.StatusCode != c.Expect.Status {
			return fmt.Errorf("%s: expected HTTP %d, got %d (%s)", c.ID, c.Expect.Status, resp.StatusCode, respBody)
		}
		if err := wire.ValidateResponseHeaders(resp.Header); err != nil {
			return fmt.Errorf("%s: %w", c.ID, err)
		}
		if c.Expect.Outcome == "ok" {
			res, err := wire.ValidateSuccessEnvelope([]byte(respBody))
			if err != nil {
				return fmt.Errorf("%s: invalid success envelope (%s): %w", c.ID, respBody, err)
			}
			if !d.resultEqual(c.Method, c.Expect.Result, res) {
				return fmt.Errorf("%s: result mismatch\nwant: %s\ngot:  %s", c.ID, string(c.Expect.Result), string(res))
			}
			continue
		}
		code, msg, details, err := wire.ValidateErrorEnvelope([]byte(respBody))
		if err != nil {
			return fmt.Errorf("%s: invalid error envelope (%s): %w", c.ID, respBody, err)
		}
		if code != c.Expect.Code {
			return fmt.Errorf("%s: expected error.code %q, got %q (%s)", c.ID, c.Expect.Code, code, respBody)
		}
		if c.Expect.Message != "" && msg != c.Expect.Message {
			return fmt.Errorf("%s: expected error.message %q, got %q", c.ID, c.Expect.Message, msg)
		}
		if exp := bytes.TrimSpace(c.Expect.Details); len(exp) > 0 {
			if bytes.Equal(exp, []byte("null")) {
				if len(details) > 0 {
					return fmt.Errorf("%s: expected no details key in the answer, got %s", c.ID, string(details))
				}
			} else if len(details) == 0 || !jsonEqual(exp, details) {
				return fmt.Errorf("%s: error.details mismatch\nwant: %s\ngot:  %s", c.ID, string(exp), string(details))
			}
		}
		if err := d.checkRefusal(code, msg, sent); err != nil {
			return fmt.Errorf("%s: %w", c.ID, err)
		}
	}
	return nil
}

// newPeerPair starts the in-process Go peers of a run: a downstream peer
// recording what reaches it and an upstream peer forwarding to it, both
// started with desc (nil for the bare run).
func newPeerPair(suite *peer.VectorSuite, desc *description.Description) (*wire.Server, *httptest.Server, *peer.RequestRecorder, *httptest.Server, error) {
	cfg := wire.ServerConfig{AuthMode: wire.AuthBearer, SharedToken: suite.SharedToken, MaxBodyBytes: suite.MaxBodyBytes}
	downstreamSrv, err := peer.NewDescribedConformanceServer(cfg, nil, desc)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("create downstream server: %w", err)
	}
	downstreamRec := peer.NewRequestRecorder(downstreamSrv)
	downstreamTS := httptest.NewServer(downstreamRec)
	upstreamSrv, err := peer.NewDescribedConformanceServer(cfg, wire.NewClient(wire.ClientConfig{
		BaseURL: downstreamTS.URL,
		Token:   suite.SharedToken,
	}), desc)
	if err != nil {
		downstreamTS.Close()
		return nil, nil, nil, nil, fmt.Errorf("create upstream server: %w", err)
	}
	return upstreamSrv, httptest.NewServer(upstreamSrv), downstreamRec, downstreamTS, nil
}

// runDescribedSelfTest is the self-test of the described run against the Go
// peer: the bare suite re-headed, the described provider cases, and each call
// set with the reference Go client speaking for that caller.
func runDescribedSelfTest(suite *peer.VectorSuite, d *describedRun) error {
	upstreamSrv, upstreamTS, downstreamRec, downstreamTS, err := newPeerPair(suite, d.peer)
	if err != nil {
		return err
	}
	defer downstreamTS.Close()
	defer upstreamTS.Close()

	if err := runServerVectors(suite, upstreamTS.URL, true, downstreamRec, d); err != nil {
		return fmt.Errorf("server checks: %w", err)
	}
	if err := runProviderCases(d.versions.Described, upstreamTS.URL, suite.SharedToken, d); err != nil {
		return fmt.Errorf("described cases: %w", err)
	}
	upstreamSrv.SetDraining(true)
	if err := verifyDraining(upstreamTS.URL, suite.SharedToken); err != nil {
		return fmt.Errorf("draining check: %w", err)
	}
	upstreamSrv.SetDraining(false)

	dir, err := os.MkdirTemp("", "caravan-described-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for i := range d.versions.Callers {
		set := &d.versions.Callers[i]
		calls, err := set.resolve(suite, d.suiteRaw, d.versionsRaw, false)
		if err != nil {
			return err
		}
		file, err := writeCallFile(dir, suite, calls)
		if err != nil {
			return err
		}
		downstreamRec.Reset()
		redirectRec := peer.NewRequestRecorder(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		redirectTS := httptest.NewServer(redirectRec)
		faultPeer := peer.NewFaultPeer(upstreamSrv, vectorsOf(calls))
		faultPeer.SetRedirectTargetURL(redirectTS.URL + "/target")
		faultTS := httptest.NewServer(faultPeer)
		var out bytes.Buffer
		err = peer.RunGoClientDriverAs(faultTS.URL, file, set.Hops.Request, false, false, &out)
		if err == nil {
			// The reference Go client sends each vector's arguments as written;
			// the provider's description states the same parameters for each
			// set's calls, and the calls of an older set are a subset of them.
			err = verifyClientRun(suite, calls, faultPeer, redirectRec, out.Bytes(), set.Hops.Request, d, d.provider)
		}
		if err == nil {
			err = verifyDownstreamRequestsAs(suite.SharedToken, vectorsOf(calls), downstreamRec, set.Hops.Onward)
		}
		faultTS.Close()
		redirectTS.Close()
		if err != nil {
			return fmt.Errorf("%s caller: %w", set.Hops.Request, err)
		}
	}
	return nil
}

// callerCalls resolves the call set of the caller under test and writes the
// file its driver reads with --vectors.
func (d *describedRun) callerCalls(suite *peer.VectorSuite, dir string, skipFaults bool) (*CallerSet, []resolvedCall, string, error) {
	set, err := d.versions.callerSet(d.caller.Version.String())
	if err != nil {
		return nil, nil, "", err
	}
	if set.Hops.Request != d.caller.Identity() || set.Hops.Onward != d.provider.Identity() {
		return nil, nil, "", fmt.Errorf("call set %s expects %s then %s; the run is %s calling %s", set.Caller, set.Hops.Request, set.Hops.Onward, d.caller.Identity(), d.provider.Identity())
	}
	calls, err := set.resolve(suite, d.suiteRaw, d.versionsRaw, d.typed)
	if err != nil {
		return nil, nil, "", err
	}
	if skipFaults {
		kept := calls[:0]
		for _, c := range calls {
			if c.PeerFault == nil {
				kept = append(kept, c)
			}
		}
		calls = kept
	}
	if len(calls) == 0 {
		return nil, nil, "", errors.New("the call set has no calls to run")
	}
	file, err := writeCallFile(dir, suite, calls)
	if err != nil {
		return nil, nil, "", err
	}
	return set, calls, file, nil
}

func vectorsOf(calls []resolvedCall) []peer.Vector {
	out := make([]peer.Vector, len(calls))
	for i, c := range calls {
		out[i] = c.Vector
	}
	return out
}

func asCalls(vectors []peer.Vector) []resolvedCall {
	out := make([]resolvedCall, len(vectors))
	for i, v := range vectors {
		out[i] = resolvedCall{Vector: v}
	}
	return out
}

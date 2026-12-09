package wire_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/conformance/wire"
)

// countingBody counts every Read the server makes on a request body.
type countingBody struct {
	r     io.Reader
	reads int
}

func (c *countingBody) Read(p []byte) (int, error) {
	c.reads++
	return c.r.Read(p)
}

func (c *countingBody) Close() error { return nil }

func step5Server(t *testing.T, version string, maxBody int64) *wire.Server {
	t.Helper()
	srv, err := wire.NewServer(wire.ServerConfig{AuthMode: wire.AuthNone, MaxBodyBytes: maxBody})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.RegisterInterface(wire.InterfaceSpec{
		Name:    "Billing",
		Version: version,
		Methods: map[string]wire.MethodFunc{
			"ping": func(ctx context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
				return "ok", nil, nil
			},
		},
	})
	return srv
}

// dispatch serves one call in process with a counting body and returns the
// status, the decoded error (if any) and the number of body reads made
// before ServeHTTP returned.
func dispatch(t *testing.T, srv *wire.Server, method, header string, body string, contentLength int64) (int, wire.ErrorBody, int) {
	t.Helper()
	cb := &countingBody{r: strings.NewReader(body)}
	req := httptest.NewRequest(http.MethodPost, "/_caravan/rpc/Billing/"+method, nil)
	req.Body = cb
	req.ContentLength = contentLength
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(wire.HeaderWireVersion, wire.Version)
	if header != "" {
		req.Header.Set(wire.HeaderInterface, header)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	reads := cb.reads
	var env struct {
		OK    bool           `json:"ok"`
		Error wire.ErrorBody `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode answer %q: %v", rec.Body.String(), err)
	}
	return rec.Code, env.Error, reads
}

// tokenCount counts occurrences of tok in s bounded on both sides by the
// start or end of s or a character that cannot belong to an identity.
func tokenCount(s, tok string) int {
	inIdentity := func(b byte) bool {
		return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '@' || b == '.' || b == '_' || b == '-' || b == '+'
	}
	n := 0
	for i := 0; ; {
		j := strings.Index(s[i:], tok)
		if j < 0 {
			return n
		}
		at := i + j
		end := at + len(tok)
		if (at == 0 || !inIdentity(s[at-1])) && (end == len(s) || !inIdentity(s[end])) {
			n++
		}
		i = at + 1
	}
}

var describedMismatches = map[string]string{
	"missing":           "",
	"bare":              "Billing",
	"newer minor":       "Billing@1.3.0",
	"other major":       "Billing@2.0.0",
	"older major":       "Billing@0.2.0",
	"two components":    "Billing@1.2",
	"leading zero":      "Billing@01.2.0",
	"prerelease":        "Billing@1.2.0-rc1",
	"wrong name":        "Other@1.2.0",
	"wrong name, case":  "billing@1.2.0",
	"patch above bound": "Billing@1.2.9007199254740992",
	"identity repeated": "Billing@Billing@1.2.0",
	"empty version":     "Billing@",
	"non-ASCII digit":   "Billing@1.2.١",
}

// TestDescribedStep5Answers: every refusal by a described provider is 400
// interface-mismatch, names the provider's identity exactly once as a token,
// and does not repeat the caller's header; the compatible headers are served.
func TestDescribedStep5Answers(t *testing.T) {
	srv := step5Server(t, "1.2.0", 0)
	const identity = "Billing@1.2.0"
	for name, header := range describedMismatches {
		t.Run(name, func(t *testing.T) {
			status, e, _ := dispatch(t, srv, "ping", header, `{"args":{}}`, -1)
			if status != http.StatusBadRequest || e.Code != wire.CodeInterfaceMismatch {
				t.Fatalf("got %d %s %q, want 400 interface-mismatch", status, e.Code, e.Message)
			}
			if n := tokenCount(e.Message, identity); n != 1 {
				t.Fatalf("message %q names %s %d times as a token, want once", e.Message, identity, n)
			}
			if header != "" && header != "Billing" {
				rest := strings.Replace(e.Message, identity, "", 1)
				if strings.Contains(rest, header) {
					t.Fatalf("message %q repeats the caller's header %q", e.Message, header)
				}
			}
		})
	}
	for _, header := range []string{"Billing@1.2.0", "Billing@1.1.0", "Billing@1.0.9", "Billing@1.2.7", "Billing@1.2.9007199254740991"} {
		status, e, _ := dispatch(t, srv, "ping", header, `{"args":{}}`, -1)
		if status != http.StatusOK {
			t.Errorf("%s: got %d %s %q, want 200", header, status, e.Code, e.Message)
		}
	}
}

// TestBareStep5AnswersUnchanged: a provider with no description keeps its
// answers word for word and refuses every "@" header.
func TestBareStep5AnswersUnchanged(t *testing.T) {
	srv := step5Server(t, "", 0)
	want := map[string]string{
		"":              "missing X-Caravan-Rpc-Interface header",
		"Billing@1.0.0": "expected X-Caravan-Rpc-Interface: Billing",
		"Billing@":      "expected X-Caravan-Rpc-Interface: Billing",
		"Other":         "expected X-Caravan-Rpc-Interface: Billing",
	}
	for header, message := range want {
		status, e, reads := dispatch(t, srv, "ping", header, `{"args":{}}`, -1)
		if status != http.StatusBadRequest || e.Code != wire.CodeInterfaceMismatch || e.Message != message || reads != 0 {
			t.Errorf("header %q: got %d %s %q (%d reads), want 400 interface-mismatch %q, no reads", header, status, e.Code, e.Message, reads, message)
		}
	}
	if status, _, _ := dispatch(t, srv, "ping", "Billing", `{"args":{}}`, -1); status != http.StatusOK {
		t.Errorf("bare header: got %d, want 200", status)
	}
}

// TestStep5ZeroBodyReads: on each kind of mismatch the request body is not
// read at all by the time the handler returns; a matching header (the
// positive control) reads it. Unknown methods, before Step 5, read nothing.
func TestStep5ZeroBodyReads(t *testing.T) {
	srv := step5Server(t, "1.2.0", 0)
	for name, header := range describedMismatches {
		if _, _, reads := dispatch(t, srv, "ping", header, `{"args":{}}`, -1); reads != 0 {
			t.Errorf("%s (%q): %d body reads, want 0", name, header, reads)
		}
	}
	if _, _, reads := dispatch(t, srv, "nope", "Billing@1.2.0", `{"args":{}}`, -1); reads != 0 {
		t.Errorf("unknown method: %d body reads, want 0", reads)
	}
	status, _, reads := dispatch(t, srv, "ping", "Billing@1.2.0", `{"args":{}}`, -1)
	if status != http.StatusOK || reads == 0 {
		t.Fatalf("positive control: got %d with %d reads, want 200 with the body read", status, reads)
	}
}

// TestStep5BeforeBodyLimit: an oversized body with a mismatched header is
// answered 400 interface-mismatch, not 413 (Step 5 before Step 6).
func TestStep5BeforeBodyLimit(t *testing.T) {
	srv := step5Server(t, "1.2.0", 16)
	body := `{"args":{"pad":"` + strings.Repeat("x", 64) + `"}}`
	status, e, reads := dispatch(t, srv, "ping", "Billing@1.3.0", body, int64(len(body)))
	if status != http.StatusBadRequest || e.Code != wire.CodeInterfaceMismatch || reads != 0 {
		t.Fatalf("got %d %s with %d reads, want 400 interface-mismatch with none", status, e.Code, reads)
	}
	status, e, _ = dispatch(t, srv, "ping", "Billing@1.2.0", body, int64(len(body)))
	if status != http.StatusRequestEntityTooLarge || e.Code != wire.CodePayloadTooLarge {
		t.Fatalf("matching header: got %d %s, want 413 payload-too-large", status, e.Code)
	}

}

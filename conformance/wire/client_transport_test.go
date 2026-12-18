package wire_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/paulxiep/caravan/conformance/wire"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	return f(req)
}

func callWithTransport(rt roundTripFunc, jar http.CookieJar) error {
	c := wire.NewClient(wire.ClientConfig{
		BaseURL:    "http://example.test",
		HTTPClient: &http.Client{Transport: rt, Jar: jar},
	})
	return c.Call(context.Background(), "Conformance", "", "ping", nil, nil)
}

func TestClientPreservesConfiguredCookieJar(t *testing.T) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse("http://example.test/")
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(u, []*http.Cookie{{Name: "theme", Value: "dark", Path: "/"}})
	calls := 0
	callErr := callWithTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if got := req.Header.Get("Cookie"); got != "theme=dark" {
			t.Errorf("outgoing cookie %q, want theme=dark", got)
		}
		h := make(http.Header)
		h.Set("Set-Cookie", "theme=light; Path=/")
		return &http.Response{StatusCode: 401, Header: h, Body: http.NoBody, Request: req}, nil
	}, jar)
	if _, ok := callErr.(*wire.AuthError); !ok || calls != 1 {
		t.Errorf("calls=%d error=%v", calls, callErr)
	}
	if got := jar.Cookies(u); len(got) != 1 || got[0].Value != "light" {
		t.Errorf("jar after response %v, want theme=light", got)
	}
}

func TestClientHandlesNilBodyFromInjectedTransport(t *testing.T) {
	defer func() {
		if v := recover(); v != nil {
			t.Errorf("Call panicked on zero-length nil-body response: %v", v)
		}
	}()
	err := callWithTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 403, ContentLength: 0, Request: req}, nil
	}, nil)
	if e, ok := err.(*wire.TransportError); !ok || e.Status != 403 || e.Code != "" {
		t.Errorf("want transport 403 and empty code, got %v", err)
	}
}

type failingReader struct {
	err error
}

func (r failingReader) Read([]byte) (int, error) {
	return 0, r.err
}

func TestClientBoundsReadFailureDiagnosticsAndKeepsCause(t *testing.T) {
	longErr := errors.New(strings.Repeat("x", 700))
	for _, status := range []int{503, 401, 400} {
		err := callWithTransport(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: status,
				Body:       io.NopCloser(failingReader{err: longErr}),
				Request:    req,
			}, nil
		}, nil)
		if !errors.Is(err, longErr) {
			t.Errorf("status %d: expected Unwrap to preserve full read error, got %v", status, err)
		}
		var msg, code string
		var gotStatus int
		switch e := err.(type) {
		case *wire.TransportError:
			gotStatus, code, msg = e.Status, e.Code, e.Message
		case *wire.AuthError:
			gotStatus, code, msg = e.Status, e.Code, e.Message
		case *wire.ContractError:
			gotStatus, code, msg = e.Status, e.Code, e.Message
		default:
			t.Fatalf("status %d: unexpected error type %T (%v)", status, err, err)
		}
		if gotStatus != status || code != "" {
			t.Errorf("status %d: got status=%d code=%q", status, gotStatus, code)
		}
		if n := utf8.RuneCountInString(msg); n > 512 {
			t.Errorf("status %d: fallback length %d, want at most 512", status, n)
		}
	}
}

func TestClientRedirectMalformedLocationAndCookieJar(t *testing.T) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse("http://example.test/")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	callErr := callWithTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		h := make(http.Header)
		h.Set("Location", "/example%")
		h.Set("Set-Cookie", "sid=abc; Path=/")
		h.Set("Content-Type", "application/json")
		h.Set("X-Caravan-Rpc-Version", "2")
		body := io.NopCloser(strings.NewReader(`{"ok":false,"error":{"code":"Odd","message":"m"}}`))
		return &http.Response{StatusCode: 302, Body: body, Header: h, Request: req}, nil
	}, jar)
	e, ok := callErr.(*wire.TransportError)
	if !ok || e.Status != 302 || e.Code != "Odd" || e.Message != "m" || calls != 1 {
		t.Errorf("want 302 Odd m and one request, got %v after %d requests", callErr, calls)
	}
	if got := jar.Cookies(u); len(got) != 1 || got[0].Name != "sid" || got[0].Value != "abc" {
		t.Errorf("jar after 302 %v, want sid=abc", got)
	}
}

func TestIsJSONContentTypeASCIIAndObsText(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{`application/json`, true},
		{`APPLICATION/JSON; charset=utf-8`, true},
		{`application/json; note="cafe"`, true},
		{"application/json; note=\"caf\xc3\xa9\"", true},
		{"application/json; note=\"caf\xe9\"", true},
		{"application/j\u017fon", false},
		{"appl\u0131cation/json", false},
		{"application/json; charset=utf-8; CHARSET=utf-8", false},
		{"application/json; charset = utf-8", false},
	}
	for _, tc := range cases {
		if got := wire.IsJSONContentType(tc.raw); got != tc.want {
			t.Errorf("IsJSONContentType(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

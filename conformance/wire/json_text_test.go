package wire_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/paulxiep/caravan/conformance/wire"
)

// nested is n arrays and objects around a 1, alternating.
func nested(n int) string {
	var open, end strings.Builder
	for i := range n {
		if i%2 == 0 {
			open.WriteString("[")
		} else {
			open.WriteString(`{"a":`)
		}
	}
	for i := n - 1; i >= 0; i-- {
		if i%2 == 0 {
			end.WriteString("]")
		} else {
			end.WriteString("}")
		}
	}
	return open.String() + "1" + end.String()
}

func TestRequestJSONText(t *testing.T) {
	names := make([]string, 40)
	for i := range names {
		names[i] = fmt.Sprintf(`"n%d":0`, i)
	}
	wide := strings.Join(names, ",")
	const (
		served      = ""
		badRequest  = wire.CodeBadRequest
		badArgument = wire.CodeBadArgument
	)
	for _, tc := range []struct{ name, body, want string }{
		{"args twice", `{"args":{"a":1},"args":{"a":1}}`, badRequest},
		{"args twice, once escaped", `{"args":{},"\u0061rgs":{}}`, badRequest},
		{"argument twice", `{"args":{"a":1,"a":1}}`, badArgument},
		{"argument twice, once escaped", `{"args":{"a":1,"\u0061":1}}`, badArgument},
		{"name twice in a list item", `{"args":{"a":[0,{"b":{"c":1,"c":1}}]}}`, badArgument},
		{"empty name twice", `{"args":{"a":{"":1,"":2}}}`, badArgument},
		{"name twice around a nested object", `{"args":{"a":{"b":1,"c":{"d":1},"b":2}}}`, badArgument},
		{"last of many names twice", `{"args":{"a":{` + wide + `,"n39":1}}}`, badArgument},
		{"first of many names twice", `{"args":{"a":{` + wide + `,"n0":1}}}`, badArgument},
		{"many names", `{"args":{"a":{` + wide + `},"b":{` + wide + `}}}`, served},
		{"one name in sibling objects", `{"args":{"a":[{"b":1},{"b":1}],"b":{"a":{"a":1}}}}`, served},
		{"names alike", `{"args":{"a":{"k":1,"K":1,"\u00e9":1,"e\u0301":1}}}`, served},
		{"high half", `{"args":{"a":"\ud800"}}`, badArgument},
		{"high half, then another escape", `{"args":{"a":"\ud800\n"}}`, badArgument},
		{"high half twice, then a low one", `{"args":{"a":"\ud800\ud83d\ude00"}}`, badArgument},
		{"low half", `{"args":{"a":"x\udfff"}}`, badArgument},
		{"half in a name", `{"args":{"a":{"\udc00":1}}}`, badArgument},
		{"half in an argument name", `{"args":{"\udc00":1}}`, badArgument},
		{"half in an envelope name", `{"args":{},"\udc00":1}`, badRequest},
		{"whole pair", `{"args":{"a":"\uD83D\uDE00"}}`, served},
		{"replacement character", `{"args":{"a":"\ufffd","b":"` + "\uFFFD" + `"}}`, served},
		{"escaped backslash", `{"args":{"a":"\\ud800"}}`, served},
		{"brackets in text", `{"args":{"a":"` + strings.Repeat("[{", 300) + `"}}`, served},
		{"number out of range", `{"args":{"a":[1e999]}}`, badArgument},
		{"depth 256", `{"args":{"a":` + nested(254) + `}}`, served},
		{"depth 257", `{"args":{"a":` + nested(255) + `}}`, badRequest},
		{"depth 257, empty", `{"args":{"a":` + strings.Repeat("[", 255) + strings.Repeat("]", 255) + `}}`, badRequest},
		{"wide at depth 256", `{"args":{"a":` + strings.Repeat("[", 253) + "[],{},[]" + strings.Repeat("]", 253) + `}}`, served},
		{"deeper than encoding/json reads", `{"args":{"a":` + strings.Repeat("[", 100_000), badRequest},
		{"name twice, then broken syntax", `{"args":{"a":1,"a":1}`, badRequest},
		{"half, then depth 257", `{"args":{"a":"\ud800","b":` + nested(255) + `}}`, badRequest},
		{"half, then invalid UTF-8", `{"args":{"a":"\ud800","b":"` + "\xff" + `"}}`, badRequest},
		{"name twice beside an unknown key", `{"args":{"a":1,"a":1},"b":1}`, badRequest},
		{"half in args that is no object", `{"args":["\ud800"]}`, badRequest},
		{"no object", `[{"args":{}}]`, badRequest},
		{"null", `null`, badRequest},
		{"null args", `{"args":null}`, badRequest},
		{"trailing text", `{"args":{}} {}`, badRequest},
		{"byte-order mark", "\uFEFF" + `{"args":{}}`, badRequest},
		{"empty", ``, badRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := wire.DecodeEnvelopeArgs([]byte(tc.body))
			got := served
			if err != nil {
				got = badRequest
				var badArg *wire.BadArgumentError
				if errors.As(err, &badArg) {
					got = badArgument
				}
			}
			if got != tc.want {
				t.Errorf("got %q (%v), want %q", got, err, tc.want)
			}
		})
	}
}

func TestJSONTextFaultNamesThePlaceNotTheValue(t *testing.T) {
	for body, want := range map[string]string{
		`{"args":{"a":1,"secret":{"hidden":1,"hidden":2}}}`: `argument "secret": a name is given twice, at byte 36`,
		`{"args":{"a":["hidden\ud800"]}}`:                   `argument "a": a string holds half of a surrogate pair, at byte 14`,
		`{"args":{"a":1,"a":2}}`:                            `argument "a": a name is given twice, at byte 15`,
		`{"args":{"hidden\ud800":2}}`:                       `a name holds half of a surrogate pair, at byte 9`,
	} {
		if _, err := wire.DecodeEnvelopeArgs([]byte(body)); err == nil || err.Error() != want {
			t.Errorf("%s: got %v, want %s", body, err, want)
		}
	}
}

// chain is a recursive type: each level is one object, the last holds null.
type chain struct {
	Next *chain `json:"next"`
}

func newChain(levels int) *chain {
	var c *chain
	for range levels {
		c = &chain{Next: c}
	}
	return c
}

func (c *chain) levels() int {
	n := 0
	for ; c != nil; c = c.Next {
		n++
	}
	return n
}

// service is a provider that counts the requests that reach it and the calls
// its methods run, and answers what the test sets.
type service struct {
	client   *wire.Client
	requests atomic.Int32
	calls    atomic.Int32
	log      bytes.Buffer
	result   any
	failure  *wire.ErrorBody
	err      error
}

func newService(t *testing.T) *service {
	t.Helper()
	s := &service{}
	srv, err := wire.NewServer(wire.ServerConfig{AuthMode: wire.AuthNone, ErrorLog: log.New(&s.log, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	srv.RegisterInterface(wire.InterfaceSpec{Name: "Echo", Methods: map[string]wire.MethodFunc{
		"answer": func(context.Context, map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
			s.calls.Add(1)
			return s.result, s.failure, s.err
		},
		"echo": func(_ context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
			s.calls.Add(1)
			return args["v"], nil, nil
		},
		"size": func(_ context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
			s.calls.Add(1)
			return len(args["v"]), nil, nil
		},
		"levels": func(_ context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
			s.calls.Add(1)
			var c *chain
			if err := json.Unmarshal(args["c"], &c); err != nil {
				return nil, nil, err
			}
			return c.levels(), nil, nil
		},
	}})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		srv.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	s.client = wire.NewClient(wire.ClientConfig{BaseURL: ts.URL})
	return s
}

func (s *service) call(method string, args map[string]any, out any) error {
	return s.client.Call(context.Background(), "Echo", "", method, args, out)
}

// wantInternal checks that the caller got a complete 500 internal and that the
// provider reported the fault once.
func (s *service) wantInternal(t *testing.T, err error) {
	t.Helper()
	var transport *wire.TransportError
	if !errors.As(err, &transport) || transport.Status != http.StatusInternalServerError || transport.Code != wire.CodeInternal {
		t.Errorf("got %v, want 500 internal", err)
	}
	if got := s.log.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "/_caravan/rpc/Echo/answer") {
		t.Errorf("report: got %q, want one line that names the method", got)
	}
}

func TestDepthWithTypedValuesInBothRoles(t *testing.T) {
	// The last is past the 10000 levels that encoding/json itself reads.
	for _, depth := range []int{255, 256, 257, 20_000} {
		t.Run(fmt.Sprint(depth), func(t *testing.T) {
			fits := depth <= 256

			s := newService(t)
			argument := newChain(depth - 2) // the envelope and "args"
			var levels int
			err := s.call("levels", map[string]any{"c": argument}, &levels)
			if fits && (err != nil || levels != depth-2) {
				t.Errorf("argument: %d levels arrived, %v", levels, err)
			}
			var contract *wire.ContractError
			if !fits && (!errors.As(err, &contract) || contract.Status != 0 || contract.Code != wire.CodeBadArgument || s.requests.Load() != 0) {
				t.Errorf("argument: got %v after %d requests, want a refusal before any", err, s.requests.Load())
			}

			s = newService(t)
			s.result = newChain(depth - 1) // the envelope
			var result *chain
			err = s.call("answer", nil, &result)
			if fits && (err != nil || result.levels() != depth-1) {
				t.Errorf("result: %d levels arrived, %v", result.levels(), err)
			}
			if !fits {
				s.wantInternal(t, err)
			}

			s = newService(t)
			details, err := json.Marshal(newChain(depth - 2)) // the envelope and "error"
			if err != nil {
				t.Fatal(err)
			}
			s.failure = &wire.ErrorBody{Code: "Deep", Message: "m", Details: details}
			err = s.call("answer", nil, nil)
			var remote *wire.RemoteError
			if fits && (!errors.As(err, &remote) || !bytes.Equal(remote.Details, details)) {
				t.Errorf("details: got %v", err)
			}
			if !fits {
				s.wantInternal(t, err)
			}
		})
	}
}

const brokenText = "a\xffb"

type ownJSON string

func (o ownJSON) MarshalJSON() ([]byte, error) { return []byte(o), nil }

// repairing encodes itself through encoding/json, which replaces broken text.
type repairing struct{ text []string }

func (r repairing) MarshalJSON() ([]byte, error) { return json.Marshal(r.text) }

type onPointer struct{ text string }

func (o *onPointer) MarshalJSON() ([]byte, error) { return json.Marshal(o.text) }

type ownText string

func (o ownText) MarshalText() ([]byte, error) { return []byte(o), nil }

type textKey struct{ text string }

func (k textKey) MarshalText() ([]byte, error) { return []byte(k.text), nil }

type record struct {
	Name string `json:"name"`
	Skip string `json:"-"`
	note string
}

// Named has a field of the same name as Base.
type Named struct{ Name string }

type Base struct{ Name string }

type derived struct {
	*Base
	List []any
}

type panicking struct{}

func (panicking) MarshalJSON() ([]byte, error) { panic("no") }

// unwritable are values that no message can hold as they are.
func unwritable() map[string]any {
	return map[string]any{
		"string":                   brokenText,
		"string beside U+FFFD":     []string{"\uFFFD", brokenText},
		"lone surrogate as bytes":  "\xed\xa0\x80",
		"struct field":             record{Name: brokenText},
		"pointer in an interface":  []any{&record{Name: brokenText}},
		"embedded struct":          derived{Base: &Base{Name: brokenText}},
		"interface in a struct":    &derived{Base: &Base{}, List: []any{1, map[string]any{"k": brokenText}}},
		"map key":                  map[string]int{brokenText: 1},
		"two map keys that merge":  map[string]int{"\xff": 1, "\xfe": 2},
		"raw invalid UTF-8":        json.RawMessage(`"` + brokenText + `"`),
		"raw lone surrogate":       json.RawMessage(`{"a":["\ud800"]}`),
		"raw name twice":           json.RawMessage(`{"a":1,"\u0061":1}`),
		"raw syntax":               json.RawMessage(`{"a":1`),
		"own JSON, invalid UTF-8":  ownJSON(`"` + brokenText + `"`),
		"own JSON, lone surrogate": ownJSON(`"\udc00"`),
		"own JSON, name twice":     []ownJSON{`{"a":1,"a":1}`},
		"own text":                 ownText(brokenText),
		"own text as a map key":    map[textKey]int{{brokenText}: 1},
		"two keys with one text":   map[samePtr]int{{new(int)}: 1, {new(int)}: 2},
		"two fields with one name": []any{struct {
			Base
			Named
		}{}},
	}
}

func TestNothingThatBreaksTheRulesIsWritten(t *testing.T) {
	for name, value := range unwritable() {

		t.Run(name, func(t *testing.T) {
			s := newService(t)
			err := s.call("answer", map[string]any{"arg": value}, nil)
			var contract *wire.ContractError
			if !errors.As(err, &contract) || contract.Status != 0 || contract.Code != wire.CodeBadArgument {
				t.Errorf("argument: got %v, want the contract error bad-argument with status 0", err)
			}
			if n := s.requests.Load(); n != 0 {
				t.Errorf("argument: %d requests were sent", n)
			}
			s.result = value
			s.wantInternal(t, s.call("answer", nil, nil))
		})
	}

	t.Run("argument name", func(t *testing.T) {
		s := newService(t)
		err := s.call("answer", map[string]any{brokenText: 1}, nil)
		var contract *wire.ContractError
		if !errors.As(err, &contract) || contract.Status != 0 || s.requests.Load() != 0 {
			t.Errorf("got %v after %d requests", err, s.requests.Load())
		}
	})
	t.Run("result that panics", func(t *testing.T) {
		s := newService(t)
		s.result = panicking{}
		s.wantInternal(t, s.call("answer", nil, nil))
	})
	for name, failure := range map[string]*wire.ErrorBody{
		"error code":                  {Code: brokenText, Message: "m"},
		"error message":               {Code: "C", Message: brokenText},
		"error details":               {Code: "C", Message: "m", Details: json.RawMessage(`{"a":"\ud800"}`)},
		"error details, name twice":   {Code: "C", Message: "m", Details: json.RawMessage(`{"a":1,"a":1}`)},
		"error details, broken bytes": {Code: "C", Message: "m", Details: json.RawMessage(`["` + brokenText + `"]`)},
	} {
		t.Run(name, func(t *testing.T) {
			s := newService(t)
			s.failure = failure
			s.wantInternal(t, s.call("answer", nil, nil))
		})
	}
	t.Run("message of a refused argument", func(t *testing.T) {
		s := newService(t)
		s.err = &wire.BadArgumentError{Message: brokenText}
		s.wantInternal(t, s.call("answer", nil, nil))
	})
}

// samePtr gives two different keys one text.
type samePtr struct{ p *int }

func (samePtr) MarshalText() ([]byte, error) { return []byte("same"), nil }

func TestRefusalNamesTheField(t *testing.T) {
	s := newService(t)
	err := s.call("answer", map[string]any{"a": 1, "order": []record{{}, {Name: "hidden\xff"}}}, nil)
	if want := "order[1].Name: text is not valid UTF-8"; err == nil || !strings.HasSuffix(err.Error(), want) || strings.Contains(err.Error(), "hidden") {
		t.Errorf("got %v, want it to end in %q", err, want)
	}
}

// binary holds bytes that are no text and writes them as base64.
type binary struct{ data string }

func (b binary) MarshalJSON() ([]byte, error) { return json.Marshal([]byte(b.data)) }

// cyclic is its own neighbour, which its JSON leaves out.
type cyclic struct {
	label string
	self  *cyclic
}

func (c *cyclic) MarshalJSON() ([]byte, error) { return json.Marshal(c.label) }

func TestValidTextIsWrittenAsItIs(t *testing.T) {
	ring := &cyclic{label: "\uFFFD"}
	ring.self = ring
	for name, tc := range map[string]struct {
		value any
		want  string
	}{
		"replacement character":       {"\uFFFD", "\"\uFFFD\""},
		"raw escaped replacement":     {json.RawMessage(`["\ufffd","\uFFFD","\\ufffd"]`), `["\ufffd","\uFFFD","\\ufffd"]`},
		"surrogate pair":              {json.RawMessage(`"\ud83d\ude00"`), `"\ud83d\ude00"`},
		"raw escaped backslash":       {json.RawMessage(`"\\ud800"`), `"\\ud800"`},
		"bytes beside U+FFFD":         {map[string]any{"b": []byte("\xff"), "t": "\uFFFD"}, "{\"b\":\"/w==\",\"t\":\"\uFFFD\"}"},
		"own base64 beside U+FFFD":    {[]any{binary{"\xff"}, "\uFFFD"}, "[\"/w==\",\"\uFFFD\"]"},
		"unwritten fields":            {[]any{record{Name: "\uFFFD", Skip: brokenText, note: brokenText}}, "[{\"name\":\"\uFFFD\"}]"},
		"nil values beside U+FFFD":    {[]any{nil, (*onPointer)(nil), (*record)(nil), derived{List: []any{"\uFFFD"}}}, "[null,null,null,{\"List\":[\"\uFFFD\"]}]"},
		"cycle that is not written":   {ring, "\"\uFFFD\""},
		"names alike, by letter case": {map[string]int{"K": 1, "k": 2}, `{"K":1,"k":2}`},
	} {
		t.Run(name, func(t *testing.T) {
			s := newService(t)
			s.result = tc.value
			var got json.RawMessage
			if err := s.call("answer", map[string]any{"arg": tc.value}, &got); err != nil || string(got) != tc.want {
				t.Errorf("got %s, %v, want %s", got, err, tc.want)
			}
			if s.log.Len() != 0 {
				t.Errorf("unexpected report %q", s.log.String())
			}
		})
	}
}

func TestRefusedRequestRunsNoMethod(t *testing.T) {
	srvCalls := 0
	srv, err := wire.NewServer(wire.ServerConfig{AuthMode: wire.AuthNone})
	if err != nil {
		t.Fatal(err)
	}
	srv.RegisterInterface(wire.InterfaceSpec{Name: "Echo", Methods: map[string]wire.MethodFunc{
		"run": func(context.Context, map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
			srvCalls++
			return nil, nil, nil
		},
	}})
	for body, code := range map[string]string{
		`{"args":{"a":{"b":1,"b":1}}}`:        wire.CodeBadArgument,
		`{"args":{"a":"\ud800"}}`:             wire.CodeBadArgument,
		`{"args":{"a":` + nested(255) + `}}`:  wire.CodeBadRequest,
		`{"args":{"a":1},"args":{"a":1}}`:     wire.CodeBadRequest,
		`{"args":{"a":"` + brokenText + `"}}`: wire.CodeBadRequest,
		`{"args":{"a":1e999,"b":"\udc00 x"}}`: wire.CodeBadArgument,
	} {
		r := httptest.NewRequest(http.MethodPost, wire.PathPrefix+"Echo/run", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(wire.HeaderWireVersion, wire.Version)
		r.Header.Set(wire.HeaderInterface, "Echo")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		got, _, _, err := wire.ValidateErrorEnvelope(w.Body.Bytes())
		if w.Code != http.StatusBadRequest || err != nil || got != code {
			t.Errorf("%.60s: got %d %s (%v), want 400 %s", body, w.Code, got, err, code)
		}
	}
	if srvCalls != 0 {
		t.Errorf("a refused request ran the method %d times", srvCalls)
	}
}

func TestAnswerJSONText(t *testing.T) {
	var status int
	var body string
	requests := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(wire.HeaderWireVersion, wire.Version)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer ts.Close()
	client := wire.NewClient(wire.ClientConfig{BaseURL: ts.URL})
	call := func(out any) error {
		requests = 0
		return client.Call(context.Background(), "Echo", "", "answer", nil, out)
	}

	status = http.StatusOK
	for _, body = range []string{
		`{"ok":true,"ok":true,"result":1}`,
		`{"ok":true,"result":1,"\u0072esult":1}`,
		`{"ok":true,"result":{"next":null,"next":null}}`,
		`{"ok":true,"result":"\ud800"}`,
		`{"ok":true,"result":{"\udc00":1}}`,
		`{"ok":true,"result":` + nested(256) + `}`,
		`{"ok":false,"error":{"code":"A","message":"m","code":"A"}}`,
		`{"ok":false,"error":{"code":"A","message":"\ud800"}}`,
		`{"ok":false,"error":{"code":"A","message":"m","details":[{"n":1,"n":1}]}}`,
		`{"ok":false,"error":{"code":"A","message":"m","details":` + nested(255) + `}}`,
	} {
		var raw json.RawMessage
		for _, out := range []any{nil, &raw, new(any)} {
			err := call(out)
			var transport *wire.TransportError
			if !errors.As(err, &transport) || transport.Status != http.StatusOK || requests != 1 {
				t.Errorf("%.80s into %T: got %v after %d requests, want one transport error with HTTP 200", body, out, err, requests)
			}
		}
		if raw != nil {
			t.Errorf("%.80s: a refused answer left the result %s", body, raw)
		}
	}

	status = http.StatusBadRequest
	for _, tc := range []struct{ body, code, message string }{
		{`{"ok":false,"error":{"code":"bad-argument","message":"m"}}`, "bad-argument", "m"},
		{`{"ok":false,"error":{"code":"a","message":"m","code":"b"}}`, "", `{"ok":false,"error":{"code":"a","message":"m","code":"b"}}`},
		{"not found", "", "not found"},
		{"not \xff found", "", ""},
	} {
		body = tc.body
		err := call(nil)
		var contract *wire.ContractError
		if !errors.As(err, &contract) || contract.Status != http.StatusBadRequest || contract.Code != tc.code || contract.Message != tc.message {
			t.Errorf("%q: got %#v, want code %q and message %q", tc.body, err, tc.code, tc.message)
		}
	}
}

// FuzzValidateValueJSON holds the check's grammar against encoding/json's: both
// take the same texts, except for what only the wire's rules refuse.
func FuzzValidateValueJSON(f *testing.F) {
	for _, seed := range []string{
		`{"args":{"a":[1,-0,0.5,1e3,-1.25E-7,true,false,null]}}`, ` [ ] `, `{}`, `[{},[]]`, `01`, `-`, `1.`, `1e`, `.5`, `+1`,
		`[1,]`, `{"a":1,}`, `{,}`, `{"a"}`, `{"a":}`, `{1:1}`, `[1 2]`, `"\u12"`, `"\x"`, `"\`, `"a`, "\"\t\"", `tru`, `nulls`, `1 1`,
		`"\"\\\/\b\f\n\r\t\u00e9\ud83d\ude00"`, "\"\x7f\"", `]`, `{"a":[}`, `{"a":1e999}`, `"\ud800"`, `{"a":1,"a":1}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		err := wire.ValidateValueJSON(raw)
		if err == nil && !json.Valid(raw) {
			t.Fatalf("accepted %q, which is not JSON", raw)
		}
		if err != nil && json.Valid(raw) {
			for _, rule := range []string{"invalid UTF-8", "given twice", "surrogate pair", "nested deeper than 256", "not a finite"} {
				if strings.Contains(err.Error(), rule) {
					return
				}
			}
			t.Fatalf("refused the JSON text %q: %v", raw, err)
		}
	})
}

package wire_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/conformance/wire"
)

// benchmarkArgument is an argument that makes a body of about size bytes.
var benchmarkArguments = []struct {
	name  string
	value func(size int) string
}{
	{"small strings", func(size int) string { return "[" + strings.Repeat(`"abcdef",`, size/9) + `""]` }},
	{"one string", func(size int) string { return `"` + strings.Repeat("a", size) + `"` }},
	{"objects", func(size int) string {
		return "[" + strings.Repeat(`{"id":12,"name":"abc","ok":true},`, size/33) + "null]"
	}},
	{"deep and wide", func(size int) string {
		deep := strings.Repeat("[", 250) + strings.Repeat("]", 250)
		return "[" + strings.Repeat(deep+",", size/501) + "null]"
	}},
}

// benchmarkOrder is an ordinary typed value.
type benchmarkOrder struct {
	ID    int      `json:"id"`
	Name  string   `json:"name"`
	Tags  []string `json:"tags"`
	Total float64  `json:"total"`
}

// loopback hands a client's request to a handler without a network.
type loopback struct{ http.Handler }

func (l loopback) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	l.ServeHTTP(w, r)
	return w.Result(), nil
}

// BenchmarkCall is a whole call, both roles: the argument is encoded, sent
// through the server, returned as the result and read back.
func BenchmarkCall(b *testing.B) {
	srv, err := wire.NewServer(wire.ServerConfig{AuthMode: wire.AuthNone, MaxBodyBytes: 8 << 20})
	if err != nil {
		b.Fatal(err)
	}
	srv.RegisterInterface(wire.InterfaceSpec{Name: "Echo", Methods: map[string]wire.MethodFunc{
		"echo": func(_ context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
			return args["v"], nil, nil
		},
	}})
	client := wire.NewClient(wire.ClientConfig{BaseURL: "http://loopback", HTTPClient: &http.Client{Transport: loopback{srv}}})
	run := func(name string, size int, value any) {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				var got json.RawMessage
				if err := client.Call(context.Background(), "Echo", "", "echo", map[string]any{"v": value}, &got); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	runRaw := func(name, text string) { run(name, len(text), json.RawMessage(text)) }
	runRaw("ordinary", `{"id":12,"name":"abc","tags":["x","y"],"total":12.5}`)
	run("ordinary, Go values", 52, benchmarkOrder{12, "abc", []string{"x", "y"}, 12.5})
	for _, a := range benchmarkArguments {
		runRaw("4MiB "+a.name, a.value(4<<20-64))
	}
	run("4MiB strings, Go values", 4<<20, slices.Repeat([]string{"abcdef"}, 4<<20/9))
	run("4MiB structs, Go values", 4<<20, slices.Repeat([]benchmarkOrder{{12, "abc", []string{"x", "y"}, 12.5}}, 4<<20/53))
	run("4MiB maps, Go values", 4<<20, slices.Repeat([]map[string]any{{"id": 12, "name": "abc", "total": 12.5}}, 4<<20/36))
	run("4MiB numbers, Go values", 4<<20, slices.Repeat([]float64{1234.5}, 4<<20/7))
}

// BenchmarkRequest is the server's reading of one request body.
func BenchmarkRequest(b *testing.B) {
	for _, a := range benchmarkArguments {
		body := []byte(`{"args":{"v":` + a.value(4<<20-64) + `}}`)
		b.Run("4MiB "+a.name, func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				raw, err := io.ReadAll(bytes.NewReader(body))
				if err != nil {
					b.Fatal(err)
				}
				if _, err := wire.DecodeEnvelopeArgs(raw); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

package main

import (
	"bytes"
	"io"
	"net/http"
	"testing"
)

type responseBody []byte

func (body responseBody) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":          {"application/json"},
			"X-Caravan-Rpc-Version": {"2"},
		},
		Body: io.NopCloser(bytes.NewReader(body)),
	}, nil
}

func TestResponseValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"out-of-range result", `{"ok":true,"result":{"values":[1e999]}}`},
		{"out-of-range details", `{"ok":false,"error":{"code":"Range","message":"range","details":[1e999]}}`},
		{"invalid UTF-8", "{\"ok\":true,\"result\":\"\xff\"}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: responseBody(tc.body)}
			got := executeCall(client, "http://fixture", "", "Conformance", vector{Method: "ping"})
			if got.Outcome != "error" || got.Category != "transport" || got.Status != http.StatusOK {
				t.Fatalf("expected transport error with HTTP 200, got %+v", got)
			}
		})
	}

	const result = `{"readings":[1.000e18,9007199254740991]}`
	client := &http.Client{Transport: responseBody(`{"ok":true,"result":` + result + `}`)}
	got := executeCall(client, "http://fixture", "", "Conformance", vector{Method: "echo"})
	if got.Outcome != "ok" || string(got.Result) != result {
		t.Fatalf("expected original finite result, got %+v", got)
	}
}

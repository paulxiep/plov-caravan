// Command independent_driver is a clean-room external client driver written
// solely against wire/wire-v2.md using only the Go standard library (zero
// imports from caravan/conformance or caravan/conformance/wire).
//
// With --description it speaks for the interface description in that file:
// it reads only the file's "name" and "version" and sends
// X-Caravan-Rpc-Interface: <name>@<version> instead of the bare name.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

type vectorFile struct {
	SharedToken string   `json:"sharedToken"`
	Vectors     []vector `json:"vectors"`
}

type traceSpec struct {
	Traceparent string `json:"traceparent"`
	Tracestate  string `json:"tracestate"`
}

type vector struct {
	ID                  string                     `json:"id"`
	Kind                string                     `json:"kind"`
	Method              string                     `json:"method"`
	Args                map[string]json.RawMessage `json:"args"`
	OmitArgs            []string                   `json:"omit_args"`
	Token               *string                    `json:"token"`
	TimeoutMS           int                        `json:"timeout_ms"`
	Trace               *traceSpec                 `json:"trace"`
	RequiresForwardPeer bool                       `json:"requires_forward_peer"`
	PeerFault           json.RawMessage            `json:"peer_fault"`
}

type outcome struct {
	ID       string
	Outcome  string
	Result   json.RawMessage
	Category string
	Status   int
	Code     string
	Message  string
	Details  json.RawMessage
}

func (o outcome) MarshalJSON() ([]byte, error) {
	if o.Outcome == "ok" {
		return json.Marshal(struct {
			ID      string          `json:"id"`
			Outcome string          `json:"outcome"`
			Result  json.RawMessage `json:"result"`
		}{
			ID:      o.ID,
			Outcome: o.Outcome,
			Result:  o.Result,
		})
	}
	return json.Marshal(struct {
		ID       string          `json:"id"`
		Outcome  string          `json:"outcome"`
		Category string          `json:"category"`
		Status   int             `json:"status"`
		Code     string          `json:"code"`
		Message  string          `json:"message"`
		Details  json.RawMessage `json:"details,omitempty"`
	}{
		ID:       o.ID,
		Outcome:  o.Outcome,
		Category: o.Category,
		Status:   o.Status,
		Code:     o.Code,
		Message:  o.Message,
		Details:  o.Details,
	})
}

func makeOKOutcome(id string, result json.RawMessage) outcome {
	return outcome{ID: id, Outcome: "ok", Result: result}
}

func makeErrorOutcome(id, category string, status int, code, message string, details json.RawMessage) outcome {
	return outcome{
		ID:       id,
		Outcome:  "error",
		Category: category,
		Status:   status,
		Code:     code,
		Message:  message,
		Details:  details,
	}
}

func main() {
	targetURL := flag.String("target-url", "", "Base URL of the Wire 2 server under test.")
	vectorsPath := flag.String("vectors", "", "Path to Wire 2 vectors JSON.")
	skipFaults := flag.Bool("skip-faults", false, "Skip vectors with peer_fault set.")
	skipForward := flag.Bool("skip-forward", false, "Skip vectors requiring a downstream peer.")
	descriptionPath := flag.String("description", "", "Interface description this caller speaks for; sends <name>@<version> instead of the bare name.")
	flag.Parse()

	if *targetURL == "" || *vectorsPath == "" {
		fmt.Fprintln(os.Stderr, "usage: independent_driver --target-url <url> --vectors <path> [--description <file>]")
		os.Exit(2)
	}

	interfaceHeader := "Conformance"
	if *descriptionPath != "" {
		identity, err := readIdentity(*descriptionPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read description: %v\n", err)
			os.Exit(1)
		}
		interfaceHeader = identity
	}

	raw, err := os.ReadFile(*vectorsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read vectors: %v\n", err)
		os.Exit(1)
	}
	var vf vectorFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		fmt.Fprintf(os.Stderr, "parse vectors: %v\n", err)
		os.Exit(1)
	}

	base := strings.TrimRight(*targetURL, "/")
	httpClient := &http.Client{}
	enc := json.NewEncoder(os.Stdout)

	for _, v := range vf.Vectors {
		if v.Kind != "call" {
			continue
		}
		hasFault := len(bytes.TrimSpace(v.PeerFault)) > 0 && string(bytes.TrimSpace(v.PeerFault)) != "null"
		if *skipFaults && hasFault {
			continue
		}
		if *skipForward && v.RequiresForwardPeer {
			continue
		}
		out := executeCall(httpClient, base, vf.SharedToken, interfaceHeader, v)
		if err := enc.Encode(out); err != nil {
			fmt.Fprintf(os.Stderr, "encode outcome: %v\n", err)
			os.Exit(1)
		}
	}
}

// readIdentity returns "<name>@<version>" from an interface description. It
// reads those two members and nothing else; the description's other content
// is for callers that decode by it.
func readIdentity(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var d struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return "", err
	}
	if d.Name == "" || d.Version == "" {
		return "", fmt.Errorf("%s: no \"name\" or \"version\"", path)
	}
	return d.Name + "@" + d.Version, nil
}

func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca := a[i]
		cb := b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

type noRedirectTransport struct {
	base http.RoundTripper
}

func (t noRedirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil {
		return resp, err
	}
	hasLocation := false
	for k := range resp.Header {
		if asciiEqualFold(k, "Location") {
			hasLocation = true
			break
		}
	}
	if resp.Body != nil && !hasLocation {
		return resp, nil
	}
	cp := *resp
	if cp.Body == nil {
		cp.Body = http.NoBody
	}
	if hasLocation && cp.Header != nil {
		hdr := cp.Header.Clone()
		for k := range hdr {
			if asciiEqualFold(k, "Location") {
				delete(hdr, k)
			}
		}
		cp.Header = hdr
	}
	return &cp, nil
}

func noRedirectClient(hc *http.Client) *http.Client {
	var cp http.Client
	if hc != nil {
		cp = *hc
	}
	base := cp.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	cp.Transport = noRedirectTransport{base: base}
	cp.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cp
}

func isHTTPTokenByte(b byte) bool {
	if (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') {
		return true
	}
	switch b {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

func isJSONContentType(raw string) bool {
	raw = strings.Trim(raw, " \t")
	mediaType := raw
	rest := ""
	if semi := strings.IndexByte(raw, ';'); semi >= 0 {
		mediaType = raw[:semi]
		rest = raw[semi:]
	}
	if !asciiEqualFold(strings.Trim(mediaType, " \t"), "application/json") {
		return false
	}
	var seen []string
	for len(rest) > 0 {
		if rest[0] != ';' {
			return false
		}
		rest = strings.TrimLeft(rest[1:], " \t")
		eq := strings.IndexByte(rest, '=')
		if eq <= 0 {
			return false
		}
		name := rest[:eq]
		for i := 0; i < len(name); i++ {
			if !isHTTPTokenByte(name[i]) {
				return false
			}
		}
		for _, prev := range seen {
			if asciiEqualFold(prev, name) {
				return false
			}
		}
		seen = append(seen, name)
		val := rest[eq+1:]
		if len(val) == 0 {
			return false
		}
		if val[0] == '"' {
			i := 1
			closed := false
			for i < len(val) {
				b := val[i]
				if b == '"' {
					i++
					closed = true
					break
				}
				if b == '\\' {
					i++
					if i >= len(val) {
						return false
					}
					b = val[i]
				}
				if (b < ' ' && b != '\t') || b == 0x7f {
					return false
				}
				i++
			}
			if !closed {
				return false
			}
			rest = strings.TrimLeft(val[i:], " \t")
		} else {
			i := 0
			for i < len(val) && isHTTPTokenByte(val[i]) {
				i++
			}
			if i == 0 {
				return false
			}
			rest = strings.TrimLeft(val[i:], " \t")
		}
	}
	return true
}

func validWireHeaders(h http.Header) bool {
	verVals := h.Values("X-Caravan-Rpc-Version")
	if len(verVals) != 1 || strings.Trim(verVals[0], " \t") != "2" {
		return false
	}
	ctVals := h.Values("Content-Type")
	if len(ctVals) != 1 {
		return false
	}
	return isJSONContentType(ctVals[0])
}

func parseStrictErrorEnvelope(raw []byte) (string, string, json.RawMessage, bool) {
	if checkMessage(raw) != nil {
		return "", "", nil, false
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil || len(top) != 2 {
		return "", "", nil, false
	}
	okRaw, hasOK := top["ok"]
	if !hasOK || string(bytes.TrimSpace(okRaw)) != "false" {
		return "", "", nil, false
	}
	errRaw, hasErr := top["error"]
	if !hasErr {
		return "", "", nil, false
	}
	var errFields map[string]json.RawMessage
	if err := json.Unmarshal(errRaw, &errFields); err != nil || errFields == nil {
		return "", "", nil, false
	}
	for k := range errFields {
		if k != "code" && k != "message" && k != "details" {
			return "", "", nil, false
		}
	}
	codeRaw, hasCode := errFields["code"]
	msgRaw, hasMsg := errFields["message"]
	if !hasCode || !hasMsg {
		return "", "", nil, false
	}
	codeTrim := bytes.TrimSpace(codeRaw)
	msgTrim := bytes.TrimSpace(msgRaw)
	if len(codeTrim) == 0 || codeTrim[0] != '"' || len(msgTrim) == 0 || msgTrim[0] != '"' {
		return "", "", nil, false
	}
	var code, message string
	if err := json.Unmarshal(codeTrim, &code); err != nil || code == "" {
		return "", "", nil, false
	}
	if err := json.Unmarshal(msgTrim, &message); err != nil {
		return "", "", nil, false
	}
	return code, message, errFields["details"], true
}

func fallbackMessage(raw []byte) string {
	if !utf8.Valid(raw) {
		return ""
	}
	s := strings.TrimSpace(string(raw))
	if utf8.RuneCountInString(s) <= 512 {
		return s
	}
	return string([]rune(s)[:512])
}

func executeCall(hc *http.Client, baseURL, defaultToken, interfaceHeader string, v vector) outcome {
	omit := make(map[string]struct{}, len(v.OmitArgs))
	for _, k := range v.OmitArgs {
		omit[k] = struct{}{}
	}
	args := make(map[string]json.RawMessage, len(v.Args))
	for k, val := range v.Args {
		if _, skip := omit[k]; !skip {
			args[k] = val
		}
	}
	bodyBytes, err := json.Marshal(map[string]any{"args": args})
	if err != nil {
		return makeErrorOutcome(v.ID, "contract", 0, "", err.Error(), nil)
	}

	timeout := 30 * time.Second
	if v.TimeoutMS > 0 {
		timeout = time.Duration(v.TimeoutMS) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	url := baseURL + "/_caravan/rpc/Conformance/" + v.Method
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, io.NopCloser(bytes.NewReader(bodyBytes)))
	if err != nil {
		return makeErrorOutcome(v.ID, "transport", 0, "", err.Error(), nil)
	}
	req.ContentLength = int64(len(bodyBytes))
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Caravan-Rpc-Version", "2")
	req.Header.Set("X-Caravan-Rpc-Interface", interfaceHeader)
	token := defaultToken
	if v.Token != nil {
		token = *v.Token
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if v.Trace != nil {
		if v.Trace.Traceparent != "" {
			req.Header.Set("traceparent", v.Trace.Traceparent)
		}
		if v.Trace.Tracestate != "" {
			req.Header.Set("tracestate", v.Trace.Tracestate)
		}
	}

	client := noRedirectClient(hc)
	resp, err := client.Do(req)
	if err != nil {
		return makeErrorOutcome(v.ID, "transport", 0, "", err.Error(), nil)
	}
	if resp.Body != nil {
		defer resp.Body.Close()
	}

	var respBody []byte
	var readErr error
	if resp.Body != nil {
		respBody, readErr = io.ReadAll(resp.Body)
	}
	if resp.StatusCode == http.StatusOK {
		if readErr != nil {
			if ctx.Err() != nil {
				return makeErrorOutcome(v.ID, "transport", 0, "", readErr.Error(), nil)
			}
			return makeErrorOutcome(v.ID, "transport", 200, "", readErr.Error(), nil)
		}
		if !validWireHeaders(resp.Header) {
			return makeErrorOutcome(v.ID, "transport", 200, "", "missing or invalid Wire 2 response headers", nil)
		}
		if err := checkMessage(respBody); err != nil {
			return makeErrorOutcome(v.ID, "transport", 200, "", "invalid Wire 2 JSON text: "+err.Error(), nil)
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(respBody, &top); err != nil || top == nil {
			return makeErrorOutcome(v.ID, "transport", 200, "", "malformed JSON", nil)
		}
		okRaw, hasOK := top["ok"]
		if !hasOK {
			return makeErrorOutcome(v.ID, "transport", 200, "", "missing ok", nil)
		}
		okToken := string(bytes.TrimSpace(okRaw))
		if okToken == "true" {
			resRaw, hasResult := top["result"]
			if !hasResult || len(top) != 2 {
				return makeErrorOutcome(v.ID, "transport", 200, "", "invalid ok:true envelope", nil)
			}
			return makeOKOutcome(v.ID, resRaw)
		}
		if okToken != "false" {
			return makeErrorOutcome(v.ID, "transport", 200, "", "ok must be boolean", nil)
		}
		code, message, details, ok := parseStrictErrorEnvelope(respBody)
		if !ok {
			return makeErrorOutcome(v.ID, "transport", 200, "", "invalid ok:false envelope", nil)
		}
		return makeErrorOutcome(v.ID, "remote", 200, code, message, details)
	}

	if readErr != nil && ctx.Err() != nil {
		return makeErrorOutcome(v.ID, "transport", 0, "", readErr.Error(), nil)
	}

	category := "transport"
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		category = "auth"
	case http.StatusBadRequest, http.StatusNotFound, http.StatusRequestEntityTooLarge:
		category = "contract"
	}
	if readErr != nil {
		return makeErrorOutcome(v.ID, category, resp.StatusCode, "", fallbackMessage([]byte(readErr.Error())), nil)
	}

	// The status alone decides the category. A body only supplies code and
	// message when both Wire 2 headers are valid and the body is a complete
	// strict error envelope.
	if validWireHeaders(resp.Header) {
		if code, msg, _, ok := parseStrictErrorEnvelope(respBody); ok {
			return makeErrorOutcome(v.ID, category, resp.StatusCode, code, msg, nil)
		}
	}
	return makeErrorOutcome(v.ID, category, resp.StatusCode, "", fallbackMessage(respBody), nil)
}

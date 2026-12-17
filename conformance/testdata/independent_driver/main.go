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
	"mime"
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
	ID       string          `json:"id"`
	Outcome  string          `json:"outcome"`
	Result   json.RawMessage `json:"result,omitempty"`
	Category string          `json:"category,omitempty"`
	Status   int             `json:"status,omitempty"`
	Code     string          `json:"code,omitempty"`
	Message  string          `json:"message,omitempty"`
	Details  json.RawMessage `json:"details,omitempty"`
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
	httpClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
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
		return outcome{ID: v.ID, Outcome: "error", Category: "contract", Message: err.Error()}
	}

	timeout := 30 * time.Second
	if v.TimeoutMS > 0 {
		timeout = time.Duration(v.TimeoutMS) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	url := baseURL + "/_caravan/rpc/Conformance/" + v.Method
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return outcome{ID: v.ID, Outcome: "error", Category: "transport", Message: err.Error()}
	}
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

	resp, err := hc.Do(req)
	if err != nil {
		return outcome{ID: v.ID, Outcome: "error", Category: "transport", Message: err.Error()}
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: resp.StatusCode, Message: err.Error()}
	}

	if resp.StatusCode == http.StatusOK {
		if resp.Header.Get("X-Caravan-Rpc-Version") != "2" {
			return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "missing or invalid X-Caravan-Rpc-Version header"}
		}
		mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if err != nil || mt != "application/json" {
			return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "missing or invalid Content-Type header"}
		}
		if err := checkMessage(respBody); err != nil {
			return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "invalid Wire 2 JSON text: " + err.Error()}
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(respBody, &top); err != nil || top == nil {
			return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "malformed JSON"}
		}
		okRaw, hasOK := top["ok"]
		if !hasOK {
			return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "missing ok"}
		}
		okToken := string(bytes.TrimSpace(okRaw))
		if okToken == "true" {
			resRaw, hasResult := top["result"]
			if !hasResult || len(top) != 2 {
				return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "invalid ok:true envelope"}
			}
			return outcome{ID: v.ID, Outcome: "ok", Result: resRaw}
		}
		if okToken != "false" {
			return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "ok must be boolean"}
		}
		errRaw, hasErr := top["error"]
		if !hasErr || len(top) != 2 {
			return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "invalid ok:false envelope"}
		}
		var errFields map[string]json.RawMessage
		if err := json.Unmarshal(errRaw, &errFields); err != nil || errFields == nil {
			return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "invalid error object"}
		}
		for k := range errFields {
			if k != "code" && k != "message" && k != "details" {
				return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "unexpected key in error object"}
			}
		}
		codeRaw, hasCode := errFields["code"]
		msgRaw, hasMsg := errFields["message"]
		if !hasCode || !hasMsg || string(bytes.TrimSpace(codeRaw)) == "null" || string(bytes.TrimSpace(msgRaw)) == "null" {
			return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "missing code or message in error object"}
		}
		var code, message string
		if err := json.Unmarshal(codeRaw, &code); err != nil || code == "" {
			return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "invalid error.code"}
		}
		if err := json.Unmarshal(msgRaw, &message); err != nil {
			return outcome{ID: v.ID, Outcome: "error", Category: "transport", Status: 200, Message: "invalid error.message"}
		}
		return outcome{
			ID:       v.ID,
			Outcome:  "error",
			Category: "remote",
			Status:   200,
			Code:     code,
			Message:  message,
			Details:  errFields["details"],
		}
	}

	var wireErr struct {
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	// The status alone decides the category. A body that breaks the rules gives
	// no code; its bytes are the message, unless they are no text.
	code, msg := "", ""
	if utf8.Valid(respBody) {
		msg = strings.TrimSpace(string(respBody))
	}
	if checkMessage(respBody) == nil && json.Unmarshal(respBody, &wireErr) == nil && wireErr.Error != nil {
		code = wireErr.Error.Code
		msg = wireErr.Error.Message
	}

	category := "transport"
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		category = "auth"
	case http.StatusBadRequest, http.StatusNotFound, http.StatusRequestEntityTooLarge:
		category = "contract"
	}
	return outcome{
		ID:       v.ID,
		Outcome:  "error",
		Category: category,
		Status:   resp.StatusCode,
		Code:     code,
		Message:  msg,
	}
}

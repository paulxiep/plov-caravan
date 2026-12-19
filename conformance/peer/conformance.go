// Package peer implements the Conformance reference interface server, Go client
// driver, and fault-injecting request recorder for Caravan RPC Wire 2.
package peer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/paulxiep/caravan/conformance/wire"
	"github.com/paulxiep/caravan/conformance/wire/description"
)

const InterfaceName = "Conformance"

// LoadDescription reads a Conformance interface description file with the
// reader of wire/interface.md. The described peer and the described run take
// their identities ("Conformance@<M.n.p>") from it.
func LoadDescription(path string) (*description.Description, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	d, err := description.Read(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if d.Name != InterfaceName {
		return nil, fmt.Errorf("%s: describes %q, not %s", path, d.Name, InterfaceName)
	}
	return d, nil
}

type EchoScalars struct {
	S     string  `json:"s"`
	N     int64   `json:"n"`
	F     float64 `json:"f"`
	Flag  bool    `json:"flag"`
	Maybe *string `json:"maybe"`
}

type EchoOptional struct {
	Req   string  `json:"req"`
	Label string  `json:"label"`
	Tag   *string `json:"tag"`
	Count int64   `json:"count"`
}

type BinaryRecord struct {
	Name    string     `json:"name"`
	Payload wire.Bytes `json:"payload"`
	Note    *string    `json:"note"`
}

type EchoCollections struct {
	Items  []string         `json:"items"`
	Counts map[string]int64 `json:"counts"`
	Mode   string           `json:"mode"`
	Record BinaryRecord     `json:"record"`
}

type ForwardedTrace struct {
	Traceparent string `json:"traceparent"`
	Tracestate  string `json:"tracestate"`
	Text        string `json:"text"`
}

type TraceReport struct {
	Traceparent string          `json:"traceparent"`
	Tracestate  string          `json:"tracestate"`
	Forwarded   *ForwardedTrace `json:"forwarded"`
}

// NewConformanceServer creates a Wire 2 server hosting the undescribed
// Conformance interface: it serves the bare header "Conformance" only.
func NewConformanceServer(cfg wire.ServerConfig, downstream *wire.Client) (*wire.Server, error) {
	return NewDescribedConformanceServer(cfg, downstream, nil)
}

// NewDescribedConformanceServer creates a Wire 2 server hosting Conformance
// with the identity of desc: Step 5 serves callers of the same major and a
// minor not above desc's, and the onward echo_trace call sends desc's
// identity. A nil desc is the undescribed peer of NewConformanceServer.
func NewDescribedConformanceServer(cfg wire.ServerConfig, downstream *wire.Client, desc *description.Description) (*wire.Server, error) {
	srv, err := wire.NewServer(cfg)
	if err != nil {
		return nil, err
	}
	version, onwardHeader := "", ""
	if desc != nil {
		if desc.Name != InterfaceName {
			return nil, fmt.Errorf("description names %q, not %s", desc.Name, InterfaceName)
		}
		version, onwardHeader = desc.Version.String(), desc.Identity()
	}
	srv.RegisterInterface(wire.InterfaceSpec{
		Name:    InterfaceName,
		Version: version,
		Methods: map[string]wire.MethodFunc{
			"ping":             handlePing,
			"echo_scalars":     handleEchoScalars,
			"echo_optional":    handleEchoOptional,
			"echo_bytes":       handleEchoBytes,
			"echo_collections": handleEchoCollections,
			"fail_logical":     handleFailLogical,
			"async_echo":       handleAsyncEcho,
			"echo_trace":       makeHandleEchoTrace(downstream, onwardHeader),
		},
	})
	return srv, nil
}

func rejectUnknownArgs(args map[string]json.RawMessage, allowed ...string) error {
	set := make(map[string]struct{}, len(allowed))
	for _, a := range allowed {
		set[a] = struct{}{}
	}
	for k := range args {
		if _, ok := set[k]; !ok {
			return &wire.BadArgumentError{Message: fmt.Sprintf("unknown parameter %q", k)}
		}
	}
	return nil
}

func requireRaw(args map[string]json.RawMessage, name string) (json.RawMessage, error) {
	raw, ok := args[name]
	if !ok {
		return nil, &wire.BadArgumentError{Message: fmt.Sprintf("missing required parameter %q", name)}
	}
	return raw, nil
}

func isNullJSON(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}

func decodeStrictString(raw json.RawMessage, name string) (string, error) {
	if isNullJSON(raw) {
		return "", &wire.BadArgumentError{Message: fmt.Sprintf("parameter %q must be string, not null", name)}
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", &wire.BadArgumentError{Message: fmt.Sprintf("parameter %q must be string", name)}
	}
	return s, nil
}

func decodeNullableString(raw json.RawMessage, name string) (*string, error) {
	if isNullJSON(raw) {
		return nil, nil
	}
	s, err := decodeStrictString(raw, name)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func decodeStrictBool(raw json.RawMessage, name string) (bool, error) {
	if isNullJSON(raw) {
		return false, &wire.BadArgumentError{Message: fmt.Sprintf("parameter %q must be boolean, not null", name)}
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false, &wire.BadArgumentError{Message: fmt.Sprintf("parameter %q must be boolean", name)}
	}
	return b, nil
}

func decodeStrictFloat(raw json.RawMessage, name string) (float64, error) {
	f, err := wire.ParseFiniteFloat(raw)
	if err != nil {
		return 0, &wire.BadArgumentError{Message: fmt.Sprintf("parameter %q: %v", name, err)}
	}
	return f, nil
}

func handlePing(_ context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
	if err := rejectUnknownArgs(args); err != nil {
		return nil, nil, err
	}
	return nil, nil, nil
}

func handleEchoScalars(_ context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
	if err := rejectUnknownArgs(args, "s", "n", "f", "flag", "maybe"); err != nil {
		return nil, nil, err
	}
	sRaw, err := requireRaw(args, "s")
	if err != nil {
		return nil, nil, err
	}
	nRaw, err := requireRaw(args, "n")
	if err != nil {
		return nil, nil, err
	}
	fRaw, err := requireRaw(args, "f")
	if err != nil {
		return nil, nil, err
	}
	flagRaw, err := requireRaw(args, "flag")
	if err != nil {
		return nil, nil, err
	}
	maybeRaw, err := requireRaw(args, "maybe")
	if err != nil {
		return nil, nil, err
	}

	s, err := decodeStrictString(sRaw, "s")
	if err != nil {
		return nil, nil, err
	}
	n, err := wire.ParseSafeInt(nRaw)
	if err != nil {
		return nil, nil, &wire.BadArgumentError{Message: fmt.Sprintf("parameter %q: %v", "n", err)}
	}
	f, err := decodeStrictFloat(fRaw, "f")
	if err != nil {
		return nil, nil, err
	}
	flag, err := decodeStrictBool(flagRaw, "flag")
	if err != nil {
		return nil, nil, err
	}
	maybe, err := decodeNullableString(maybeRaw, "maybe")
	if err != nil {
		return nil, nil, err
	}
	return EchoScalars{S: s, N: n, F: f, Flag: flag, Maybe: maybe}, nil, nil
}

func handleEchoOptional(_ context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
	if err := rejectUnknownArgs(args, "req", "label", "tag", "count"); err != nil {
		return nil, nil, err
	}
	reqRaw, err := requireRaw(args, "req")
	if err != nil {
		return nil, nil, err
	}
	req, err := decodeStrictString(reqRaw, "req")
	if err != nil {
		return nil, nil, err
	}
	label := "default"
	if raw, ok := args["label"]; ok {
		label, err = decodeStrictString(raw, "label")
		if err != nil {
			return nil, nil, err
		}
	}
	var tag *string
	if raw, ok := args["tag"]; ok {
		tag, err = decodeNullableString(raw, "tag")
		if err != nil {
			return nil, nil, err
		}
	}
	var count int64 = 7
	if raw, ok := args["count"]; ok {
		count, err = wire.ParseSafeInt(raw)
		if err != nil {
			return nil, nil, &wire.BadArgumentError{Message: fmt.Sprintf("parameter %q: %v", "count", err)}
		}
	}
	return EchoOptional{Req: req, Label: label, Tag: tag, Count: count}, nil, nil
}

func handleEchoBytes(_ context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
	if err := rejectUnknownArgs(args, "data"); err != nil {
		return nil, nil, err
	}
	raw, err := requireRaw(args, "data")
	if err != nil {
		return nil, nil, err
	}
	var b wire.Bytes
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, nil, &wire.BadArgumentError{Message: fmt.Sprintf("parameter %q: %v", "data", err)}
	}
	return b, nil, nil
}

func handleEchoCollections(_ context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
	if err := rejectUnknownArgs(args, "items", "counts", "mode", "record"); err != nil {
		return nil, nil, err
	}
	itemsRaw, err := requireRaw(args, "items")
	if err != nil {
		return nil, nil, err
	}
	countsRaw, err := requireRaw(args, "counts")
	if err != nil {
		return nil, nil, err
	}
	modeRaw, err := requireRaw(args, "mode")
	if err != nil {
		return nil, nil, err
	}
	recRaw, err := requireRaw(args, "record")
	if err != nil {
		return nil, nil, err
	}

	if isNullJSON(itemsRaw) {
		return nil, nil, &wire.BadArgumentError{Message: `parameter "items" must be array, not null`}
	}
	var itemElems []json.RawMessage
	if err := json.Unmarshal(itemsRaw, &itemElems); err != nil || itemElems == nil {
		return nil, nil, &wire.BadArgumentError{Message: fmt.Sprintf("parameter %q: expected array of strings", "items")}
	}
	items := make([]string, len(itemElems))
	for i, elem := range itemElems {
		s, err := decodeStrictString(elem, fmt.Sprintf("items[%d]", i))
		if err != nil {
			return nil, nil, err
		}
		items[i] = s
	}

	if isNullJSON(countsRaw) {
		return nil, nil, &wire.BadArgumentError{Message: `parameter "counts" must be object, not null`}
	}
	var countsMap map[string]json.RawMessage
	if err := json.Unmarshal(countsRaw, &countsMap); err != nil || countsMap == nil {
		return nil, nil, &wire.BadArgumentError{Message: fmt.Sprintf("parameter %q: expected object", "counts")}
	}
	counts := make(map[string]int64, len(countsMap))
	for k, v := range countsMap {
		iv, err := wire.ParseSafeInt(v)
		if err != nil {
			return nil, nil, &wire.BadArgumentError{Message: fmt.Sprintf("parameter counts[%q]: %v", k, err)}
		}
		counts[k] = iv
	}

	mode, err := decodeStrictString(modeRaw, "mode")
	if err != nil {
		return nil, nil, err
	}
	if mode != "fast" && mode != "safe" {
		return nil, nil, &wire.BadArgumentError{Message: fmt.Sprintf("invalid mode %q: expected fast or safe", mode)}
	}

	if isNullJSON(recRaw) {
		return nil, nil, &wire.BadArgumentError{Message: `parameter "record" must be object, not null`}
	}
	var recFields map[string]json.RawMessage
	if err := json.Unmarshal(recRaw, &recFields); err != nil || recFields == nil {
		return nil, nil, &wire.BadArgumentError{Message: fmt.Sprintf("parameter %q: expected object", "record")}
	}
	if err := rejectUnknownArgs(recFields, "name", "payload", "note"); err != nil {
		return nil, nil, err
	}
	recNameRaw, err := requireRaw(recFields, "name")
	if err != nil {
		return nil, nil, err
	}
	recPayloadRaw, err := requireRaw(recFields, "payload")
	if err != nil {
		return nil, nil, err
	}
	recName, err := decodeStrictString(recNameRaw, "record.name")
	if err != nil {
		return nil, nil, err
	}
	var recPayload wire.Bytes
	if err := json.Unmarshal(recPayloadRaw, &recPayload); err != nil {
		return nil, nil, &wire.BadArgumentError{Message: fmt.Sprintf("parameter record.payload: %v", err)}
	}
	var recNote *string
	if noteRaw, ok := recFields["note"]; ok {
		recNote, err = decodeNullableString(noteRaw, "record.note")
		if err != nil {
			return nil, nil, err
		}
	}

	return EchoCollections{
		Items:  items,
		Counts: counts,
		Mode:   mode,
		Record: BinaryRecord{Name: recName, Payload: recPayload, Note: recNote},
	}, nil, nil
}

func handleFailLogical(_ context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
	if err := rejectUnknownArgs(args, "code", "message", "with_details"); err != nil {
		return nil, nil, err
	}
	codeRaw, err := requireRaw(args, "code")
	if err != nil {
		return nil, nil, err
	}
	msgRaw, err := requireRaw(args, "message")
	if err != nil {
		return nil, nil, err
	}
	code, err := decodeStrictString(codeRaw, "code")
	if err != nil {
		return nil, nil, err
	}
	msg, err := decodeStrictString(msgRaw, "message")
	if err != nil {
		return nil, nil, err
	}
	withDetails := false
	if raw, ok := args["with_details"]; ok {
		withDetails, err = decodeStrictBool(raw, "with_details")
		if err != nil {
			return nil, nil, err
		}
	}
	eb := &wire.ErrorBody{Code: code, Message: msg}
	if withDetails {
		eb.Details = json.RawMessage(`{"field":"amount","retryable":false}`)
	}
	return nil, eb, nil
}

func handleAsyncEcho(ctx context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
	if err := rejectUnknownArgs(args, "text", "delay_ms"); err != nil {
		return nil, nil, err
	}
	textRaw, err := requireRaw(args, "text")
	if err != nil {
		return nil, nil, err
	}
	text, err := decodeStrictString(textRaw, "text")
	if err != nil {
		return nil, nil, err
	}
	var delayMS int64
	if raw, ok := args["delay_ms"]; ok {
		delayMS, err = wire.ParseSafeInt(raw)
		if err != nil || delayMS < 0 {
			return nil, nil, &wire.BadArgumentError{Message: `parameter "delay_ms" must be a non-negative integer`}
		}
	}
	if delayMS > 0 {
		timer := time.NewTimer(time.Duration(delayMS) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	return text, nil, nil
}

// makeHandleEchoTrace forwards with onwardHeader as X-Caravan-Rpc-Interface:
// the peer's own identity when it is described, the bare name when empty.
func makeHandleEchoTrace(downstream *wire.Client, onwardHeader string) wire.MethodFunc {
	return func(ctx context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
		if err := rejectUnknownArgs(args, "forward", "text"); err != nil {
			return nil, nil, err
		}
		forward := false
		if raw, ok := args["forward"]; ok {
			var err error
			forward, err = decodeStrictBool(raw, "forward")
			if err != nil {
				return nil, nil, err
			}
		}
		text := ""
		if raw, ok := args["text"]; ok {
			var err error
			text, err = decodeStrictString(raw, "text")
			if err != nil {
				return nil, nil, err
			}
		}
		tc, _ := wire.TraceContextFrom(ctx)
		report := TraceReport{
			Traceparent: tc.Traceparent,
			Tracestate:  tc.Tracestate,
		}
		if forward {
			if downstream == nil {
				return nil, nil, errors.New("downstream peer not configured")
			}
			var sub TraceReport
			if err := downstream.Call(ctx, InterfaceName, onwardHeader, "echo_trace", map[string]any{
				"forward": false,
				"text":    text,
			}, &sub); err != nil {
				return nil, nil, err
			}
			report.Forwarded = &ForwardedTrace{
				Traceparent: sub.Traceparent,
				Tracestate:  sub.Tracestate,
				Text:        text,
			}
		}
		return report, nil, nil
	}
}

// VectorSuite mirrors conformance/vectors/wire-v2.json.
type VectorSuite struct {
	Format       string   `json:"format"`
	WireVersion  int      `json:"wireVersion"`
	SharedToken  string   `json:"sharedToken"`
	MaxBodyBytes int64    `json:"maxBodyBytes"`
	Vectors      []Vector `json:"vectors"`
}

type Vector struct {
	ID                  string                     `json:"id"`
	Kind                string                     `json:"kind"` // "health" | "server-raw" | "call"
	Description         string                     `json:"description"`
	HTTPMethod          string                     `json:"http_method,omitempty"`
	Path                string                     `json:"path,omitempty"`
	Headers             map[string]string          `json:"headers,omitempty"`
	RawBody             string                     `json:"raw_body,omitempty"`
	RawBodyBase64       wire.Bytes                 `json:"raw_body_base64,omitempty"`
	PadBodyToBytes      *int                       `json:"pad_body_to_bytes,omitempty"`
	RepeatBodyBytes     int                        `json:"repeat_body_bytes,omitempty"`
	Method              string                     `json:"method,omitempty"`
	Args                map[string]json.RawMessage `json:"args,omitempty"`
	OmitArgs            []string                   `json:"omit_args,omitempty"`
	Token               *string                    `json:"token,omitempty"`
	TimeoutMS           int                        `json:"timeout_ms,omitempty"`
	Trace               *wire.TraceContext         `json:"trace,omitempty"`
	RequiresForwardPeer bool                       `json:"requires_forward_peer,omitempty"`
	PeerFault           *PeerFault                 `json:"peer_fault,omitempty"`
	Expect              Expectation                `json:"expect"`
}

type HeaderField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type PeerFault struct {
	Type                  string        `json:"type"` // "http_error" | "malformed_json" | "raw_response" | "redirect" | "hang_ms"
	Status                int           `json:"status,omitempty"`
	Code                  string        `json:"code,omitempty"`
	Message               string        `json:"message,omitempty"`
	RawBody               string        `json:"raw_body,omitempty"`
	RawBodyBase64         *string       `json:"raw_body_base64,omitempty"`
	OmitHeaders           []string      `json:"omit_headers,omitempty"`            // raw_response only
	Headers               []HeaderField `json:"headers,omitempty"`                 // raw_response only
	DeclaredContentLength *int          `json:"declared_content_length,omitempty"` // raw_response only
	Location              string        `json:"location,omitempty"`
	MS                    int           `json:"ms,omitempty"`
}

type Expectation struct {
	Outcome  string          `json:"outcome"`            // "ok" | "error"
	Status   int             `json:"status,omitempty"`   // expected HTTP status for server-raw/health/contract/auth/transport
	Category string          `json:"category,omitempty"` // "remote" | "contract" | "auth" | "transport"
	Code     *string         `json:"code,omitempty"`
	Message  *string         `json:"message,omitempty"`
	Timeout  bool            `json:"timeout,omitempty"` // true for client-side deadline expiry expectations
	Result   json.RawMessage `json:"result,omitempty"`
	Details  json.RawMessage `json:"details,omitempty"`
}

// DriverOutcome is one JSONL line printed by a client driver.
type DriverOutcome struct {
	ID       string          `json:"id"`
	Outcome  string          `json:"outcome"`
	Result   json.RawMessage `json:"result,omitempty"`
	Category string          `json:"category,omitempty"`
	Status   int             `json:"status,omitempty"`
	Code     string          `json:"code,omitempty"`
	Message  string          `json:"message,omitempty"`
	Details  json.RawMessage `json:"details,omitempty"`
	// Declared is written, in the described run, by a caller built from its
	// description on a remote error: true for the declared (typed) error,
	// false for the generic remote error.
	Declared *bool `json:"declared,omitempty"`
}

// MarshalJSON encodes DriverOutcome with all required per-outcome keys present
// (never omitting "result": null on ok or "status": 0 / "code": "" / "message": "" on error).
func (d DriverOutcome) MarshalJSON() ([]byte, error) {
	if d.Outcome == "ok" {
		res := d.Result
		if len(res) == 0 {
			res = json.RawMessage("null")
		}
		return json.Marshal(struct {
			ID      string          `json:"id"`
			Outcome string          `json:"outcome"`
			Result  json.RawMessage `json:"result"`
		}{
			ID:      d.ID,
			Outcome: "ok",
			Result:  res,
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
		Declared *bool           `json:"declared,omitempty"`
	}{
		ID:       d.ID,
		Outcome:  d.Outcome,
		Category: d.Category,
		Status:   d.Status,
		Code:     d.Code,
		Message:  d.Message,
		Details:  d.Details,
		Declared: d.Declared,
	})
}

// RecordedRequest captures one HTTP request seen by FaultPeer or RequestRecorder.
type RecordedRequest struct {
	VectorID       string
	Method         string
	Path           string
	Headers        http.Header
	RawBody        []byte
	Duration       time.Duration
	ClientCanceled bool
}

// FaultPeer wraps a Wire 2 reference peer for --client-cmd testing: it associates
// incoming requests with ordered call vectors, records every request in arrival
// order (catching extra retries without misclassifying identical consecutive
// vectors), and injects scripted PeerFault behaviors.
type FaultPeer struct {
	inner *wire.Server

	wg                sync.WaitGroup
	mu                sync.Mutex
	vectors           []Vector
	cursor            int
	recorded          []RecordedRequest
	redirectTargetURL string
}

func NewFaultPeer(inner *wire.Server, callVectors []Vector) *FaultPeer {
	cp := make([]Vector, len(callVectors))
	copy(cp, callVectors)
	return &FaultPeer{
		inner:   inner,
		vectors: cp,
	}
}

// SetRedirectTargetURL configures the live loopback destination substituted for
// "{redirect_url}" in scripted redirect and 3xx raw_response Location headers.
func (fp *FaultPeer) SetRedirectTargetURL(rawURL string) {
	fp.mu.Lock()
	fp.redirectTargetURL = rawURL
	fp.mu.Unlock()
}

func (fp *FaultPeer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == wire.HealthPath {
		fp.inner.ServeHTTP(w, r)
		return
	}
	fp.wg.Add(1)
	defer fp.wg.Done()

	start := time.Now()
	rawBody, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(rawBody))

	fp.mu.Lock()
	var active *Vector
	idx := fp.cursor
	fp.cursor++
	if idx < len(fp.vectors) {
		active = &fp.vectors[idx]
	}
	rec := RecordedRequest{
		Method:  r.Method,
		Path:    r.URL.Path,
		Headers: r.Header.Clone(),
		RawBody: append([]byte(nil), rawBody...),
	}
	if active != nil {
		rec.VectorID = active.ID
	}
	fp.recorded = append(fp.recorded, rec)
	slot := len(fp.recorded) - 1
	redirectTarget := fp.redirectTargetURL
	fp.mu.Unlock()

	if active != nil && active.PeerFault != nil {
		serveFault(w, r, active.PeerFault, redirectTarget)
	} else {
		fp.inner.ServeHTTP(w, r)
	}

	elapsed := time.Since(start)
	canceled := r.Context().Err() != nil
	fp.mu.Lock()
	fp.recorded[slot].Duration = elapsed
	fp.recorded[slot].ClientCanceled = canceled
	fp.mu.Unlock()
}

func (fp *FaultPeer) Recorded() []RecordedRequest {
	fp.wg.Wait()
	fp.mu.Lock()
	defer fp.mu.Unlock()
	out := make([]RecordedRequest, len(fp.recorded))
	copy(out, fp.recorded)
	return out
}

func expandLocation(loc, redirectTarget string) string {
	if redirectTarget == "" {
		return loc
	}
	return strings.ReplaceAll(loc, "{redirect_url}", redirectTarget)
}

func rawFaultBodyBytes(f *PeerFault) ([]byte, error) {
	if f.RawBodyBase64 != nil {
		return base64.StdEncoding.Strict().DecodeString(*f.RawBodyBase64)
	}
	return []byte(f.RawBody), nil
}

func serveFault(w http.ResponseWriter, r *http.Request, f *PeerFault, redirectTarget string) {
	switch f.Type {
	case "http_error":
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(wire.HeaderWireVersion, wire.Version)
		w.WriteHeader(f.Status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": false,
			"error": wire.ErrorBody{
				Code:    f.Code,
				Message: f.Message,
			},
		})
	case "malformed_json":
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(wire.HeaderWireVersion, wire.Version)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{not valid json"))
	case "raw_response":
		status := f.Status
		if status == 0 {
			status = http.StatusOK
		}
		bodyBytes, err := rawFaultBodyBytes(f)
		if err != nil {
			bodyBytes = nil
		}
		loc := expandLocation(f.Location, redirectTarget)
		if len(f.Headers) > 0 || f.DeclaredContentLength != nil {
			rc := http.NewResponseController(w)
			conn, bufrw, err := rc.Hijack()
			if err == nil {
				defer conn.Close()
				omitCT := false
				omitVer := false
				for _, name := range f.OmitHeaders {
					if strings.EqualFold(name, "Content-Type") {
						omitCT = true
					}
					if strings.EqualFold(name, wire.HeaderWireVersion) {
						omitVer = true
					}
				}
				overrideCT := false
				overrideVer := false
				for _, hf := range f.Headers {
					if strings.EqualFold(hf.Name, "Content-Type") {
						overrideCT = true
					}
					if strings.EqualFold(hf.Name, wire.HeaderWireVersion) {
						overrideVer = true
					}
				}
				statusText := http.StatusText(status)
				if statusText == "" {
					statusText = "Status"
				}
				_, _ = fmt.Fprintf(bufrw, "HTTP/1.1 %d %s\r\n", status, statusText)
				if !omitCT && !overrideCT {
					_, _ = fmt.Fprintf(bufrw, "Content-Type: application/json\r\n")
				}
				if !omitVer && !overrideVer {
					_, _ = fmt.Fprintf(bufrw, "%s: %s\r\n", wire.HeaderWireVersion, wire.Version)
				}
				for _, hf := range f.Headers {
					_, _ = fmt.Fprintf(bufrw, "%s: %s\r\n", hf.Name, hf.Value)
				}
				if loc != "" {
					_, _ = fmt.Fprintf(bufrw, "Location: %s\r\n", loc)
				}
				cl := len(bodyBytes)
				if f.DeclaredContentLength != nil {
					cl = *f.DeclaredContentLength
				}
				_, _ = fmt.Fprintf(bufrw, "Content-Length: %d\r\nConnection: close\r\n\r\n", cl)
				if len(bodyBytes) > 0 {
					_, _ = bufrw.Write(bodyBytes)
				}
				_ = bufrw.Flush()
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(wire.HeaderWireVersion, wire.Version)
		for _, name := range f.OmitHeaders {
			// A present nil slice also suppresses net/http's automatic Content-Type.
			w.Header()[http.CanonicalHeaderKey(name)] = nil
		}
		if loc != "" {
			w.Header().Set("Location", loc)
		}
		w.WriteHeader(status)
		_, _ = w.Write(bodyBytes)
	case "redirect":
		status := f.Status
		if status == 0 {
			status = http.StatusTemporaryRedirect
		}
		if f.Location != "" {
			w.Header().Set("Location", expandLocation(f.Location, redirectTarget))
		}
		w.Header().Set(wire.HeaderWireVersion, wire.Version)
		w.WriteHeader(status)
	case "hang_ms":
		timer := time.NewTimer(time.Duration(f.MS) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(wire.HeaderWireVersion, wire.Version)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"result":"late"}`))
	}
}

// RequestRecorder wraps an http.Handler and records every non-health request.
type RequestRecorder struct {
	inner http.Handler

	mu       sync.Mutex
	recorded []RecordedRequest
}

// NewRequestRecorder returns an HTTP middleware that records non-health requests.
func NewRequestRecorder(inner http.Handler) *RequestRecorder {
	return &RequestRecorder{inner: inner}
}

func (rr *RequestRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == wire.HealthPath {
		rr.inner.ServeHTTP(w, r)
		return
	}
	rawBody, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(rawBody))
	rr.mu.Lock()
	rr.recorded = append(rr.recorded, RecordedRequest{
		Method:  r.Method,
		Path:    r.URL.Path,
		Headers: r.Header.Clone(),
		RawBody: append([]byte(nil), rawBody...),
	})
	rr.mu.Unlock()
	rr.inner.ServeHTTP(w, r)
}

func (rr *RequestRecorder) Recorded() []RecordedRequest {
	rr.mu.Lock()
	defer rr.mu.Unlock()
	out := make([]RecordedRequest, len(rr.recorded))
	copy(out, rr.recorded)
	return out
}

func (rr *RequestRecorder) Reset() {
	rr.mu.Lock()
	defer rr.mu.Unlock()
	rr.recorded = nil
}

// RecordedExchange captures one proxied RPC request and its upstream response.
type RecordedExchange struct {
	Request         RecordedRequest
	ResponseStatus  int
	ResponseHeaders http.Header
	ResponseBody    []byte
	Duration        time.Duration
}

// RecordingProxy forwards HTTP traffic to a target server without following
// redirects and records every non-health RPC exchange.
type RecordingProxy struct {
	targetURL  string
	httpClient *http.Client

	wg        sync.WaitGroup
	mu        sync.Mutex
	exchanges []RecordedExchange
}

// NewRecordingProxy returns a reverse proxy that observes every RPC exchange
// sent to targetURL.
func NewRecordingProxy(targetURL string) *RecordingProxy {
	return &RecordingProxy{
		targetURL: strings.TrimRight(targetURL, "/"),
		httpClient: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (rp *RecordingProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp.wg.Add(1)
	defer rp.wg.Done()

	start := time.Now()
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read request body failed", http.StatusBadGateway)
		return
	}
	target := rp.targetURL + r.URL.RequestURI()
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, target, bytes.NewReader(rawBody))
	if err != nil {
		http.Error(w, "build upstream request failed", http.StatusBadGateway)
		return
	}
	for k, vals := range r.Header {
		for _, v := range vals {
			upReq.Header.Add(k, v)
		}
	}
	reqRec := RecordedRequest{
		Method:  r.Method,
		Path:    r.URL.Path,
		Headers: r.Header.Clone(),
		RawBody: append([]byte(nil), rawBody...),
	}
	idx := -1
	if r.URL.Path != wire.HealthPath {
		rp.mu.Lock()
		rp.exchanges = append(rp.exchanges, RecordedExchange{Request: reqRec})
		idx = len(rp.exchanges) - 1
		rp.mu.Unlock()
	}
	upResp, err := rp.httpClient.Do(upReq)
	if err != nil {
		if idx >= 0 {
			elapsed := time.Since(start)
			rp.mu.Lock()
			rp.exchanges[idx].Duration = elapsed
			rp.mu.Unlock()
		}
		http.Error(w, "upstream request failed", http.StatusBadGateway)
		return
	}
	defer upResp.Body.Close()

	respBody, err := io.ReadAll(upResp.Body)
	if err != nil {
		if idx >= 0 {
			elapsed := time.Since(start)
			rp.mu.Lock()
			rp.exchanges[idx].ResponseStatus = upResp.StatusCode
			rp.exchanges[idx].ResponseHeaders = upResp.Header.Clone()
			rp.exchanges[idx].Duration = elapsed
			rp.mu.Unlock()
		}
		http.Error(w, "read upstream response failed", http.StatusBadGateway)
		return
	}

	if idx >= 0 {
		elapsed := time.Since(start)
		rp.mu.Lock()
		rp.exchanges[idx].ResponseStatus = upResp.StatusCode
		rp.exchanges[idx].ResponseHeaders = upResp.Header.Clone()
		rp.exchanges[idx].ResponseBody = append([]byte(nil), respBody...)
		rp.exchanges[idx].Duration = elapsed
		rp.mu.Unlock()
	}

	for k, vals := range upResp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(upResp.StatusCode)
	_, _ = w.Write(respBody)
}

func (rp *RecordingProxy) Exchanges() []RecordedExchange {
	rp.wg.Wait()
	rp.mu.Lock()
	defer rp.mu.Unlock()
	out := make([]RecordedExchange, len(rp.exchanges))
	copy(out, rp.exchanges)
	return out
}

// LoadVectorSuite reads, strictly decodes, and validates a Wire 2 vector JSON file.
func LoadVectorSuite(path string) (*VectorSuite, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseVectorSuite(raw)
}

// ParseVectorSuite strictly decodes and validates a Wire 2 vector suite JSON payload.
func ParseVectorSuite(raw []byte) (*VectorSuite, error) {
	var rawTop map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawTop); err != nil || rawTop == nil {
		return nil, errors.New("vector suite must be a JSON object")
	}
	for _, key := range []string{"format", "wireVersion", "sharedToken", "maxBodyBytes", "vectors"} {
		val, ok := rawTop[key]
		if !ok || isNullJSON(val) {
			return nil, fmt.Errorf("vector suite missing required field %q", key)
		}
	}
	if trim := bytes.TrimSpace(rawTop["sharedToken"]); len(trim) == 0 || trim[0] != '"' {
		return nil, errors.New(`vector suite field "sharedToken" must be a string`)
	}

	var rawVectors []json.RawMessage
	if err := json.Unmarshal(rawTop["vectors"], &rawVectors); err != nil || rawVectors == nil {
		return nil, errors.New(`vector suite field "vectors" must be a JSON array`)
	}
	for i, rv := range rawVectors {
		var rawVec map[string]json.RawMessage
		if err := json.Unmarshal(rv, &rawVec); err != nil || rawVec == nil {
			return nil, fmt.Errorf("vectors[%d]: must be a JSON object", i)
		}
		for _, reqKey := range []string{"id", "kind", "description", "expect"} {
			val, ok := rawVec[reqKey]
			if !ok || isNullJSON(val) {
				return nil, fmt.Errorf("vectors[%d]: missing required field %q", i, reqKey)
			}
		}
		var kind string
		if err := json.Unmarshal(rawVec["kind"], &kind); err != nil {
			return nil, fmt.Errorf("vectors[%d]: field \"kind\" must be a string", i)
		}
		var bodySource string
		for _, key := range []string{"raw_body", "raw_body_base64", "repeat_body_bytes"} {
			value, present := rawVec[key]
			if !present {
				continue
			}
			if kind != "server-raw" || isNullJSON(value) {
				return nil, fmt.Errorf("vectors[%d]: %s requires a non-null value on a server-raw vector", i, key)
			}
			if bodySource != "" {
				return nil, fmt.Errorf("vectors[%d]: %s and %s are mutually exclusive", i, bodySource, key)
			}
			bodySource = key
		}
		if padding, present := rawVec["pad_body_to_bytes"]; present && (isNullJSON(padding) || bodySource != "raw_body") {
			return nil, fmt.Errorf("vectors[%d]: pad_body_to_bytes requires a non-null length and raw_body", i)
		}
		var rawExpect map[string]json.RawMessage
		if err := json.Unmarshal(rawVec["expect"], &rawExpect); err != nil || rawExpect == nil {
			return nil, fmt.Errorf("vectors[%d]: field \"expect\" must be a JSON object", i)
		}
		if outVal, ok := rawExpect["outcome"]; !ok || isNullJSON(outVal) {
			return nil, fmt.Errorf("vectors[%d]: expect missing required field \"outcome\"", i)
		}
		for _, nonNullKey := range []string{"code", "message", "category", "status", "timeout"} {
			if rawVal, present := rawExpect[nonNullKey]; present && isNullJSON(rawVal) {
				return nil, fmt.Errorf("vectors[%d]: expect.%s must not be null", i, nonNullKey)
			}
		}
		if pfRaw, hasPF := rawVec["peer_fault"]; hasPF && !isNullJSON(pfRaw) {
			var rawPF map[string]json.RawMessage
			if err := json.Unmarshal(pfRaw, &rawPF); err == nil && rawPF != nil {
				for _, nonNullKey := range []string{"raw_body", "raw_body_base64", "headers", "omit_headers", "declared_content_length", "location"} {
					if rawVal, present := rawPF[nonNullKey]; present && isNullJSON(rawVal) {
						return nil, fmt.Errorf("vectors[%d]: peer_fault.%s must not be null", i, nonNullKey)
					}
				}
				if _, hasRaw := rawPF["raw_body"]; hasRaw {
					if _, hasB64 := rawPF["raw_body_base64"]; hasB64 {
						return nil, fmt.Errorf("vectors[%d]: peer_fault raw_body and raw_body_base64 are mutually exclusive", i)
					}
				}
			}
		}
		if kind == "call" {
			argsRaw, ok := rawVec["args"]
			if !ok || isNullJSON(argsRaw) {
				return nil, fmt.Errorf("vectors[%d]: call vector missing required object field \"args\"", i)
			}
			var argsObj map[string]json.RawMessage
			if err := json.Unmarshal(argsRaw, &argsObj); err != nil || argsObj == nil {
				return nil, fmt.Errorf("vectors[%d]: call vector \"args\" must be a JSON object", i)
			}
			var outcome string
			if err := json.Unmarshal(rawExpect["outcome"], &outcome); err == nil && outcome == "ok" {
				if _, hasResult := rawExpect["result"]; !hasResult {
					return nil, fmt.Errorf("vectors[%d]: call vector with outcome \"ok\" missing required field \"expect.result\"", i)
				}
			}
		}
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var suite VectorSuite
	if err := dec.Decode(&suite); err != nil {
		return nil, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("trailing data after vector suite JSON")
	}
	if err := ValidateVectorSuite(&suite); err != nil {
		return nil, err
	}
	return &suite, nil
}

// ValidateVectorSuite enforces the public Wire 2 vector suite schema.
func ValidateVectorSuite(suite *VectorSuite) error {
	if suite == nil {
		return errors.New("nil vector suite")
	}
	if suite.Format != "build.caravanserai.rpc.vectors" {
		return fmt.Errorf("unsupported vector suite format %q (expected %q)", suite.Format, "build.caravanserai.rpc.vectors")
	}
	if suite.WireVersion != 2 {
		return fmt.Errorf("unsupported wireVersion %d (expected 2)", suite.WireVersion)
	}
	if suite.MaxBodyBytes <= 0 {
		return fmt.Errorf("maxBodyBytes must be positive, got %d", suite.MaxBodyBytes)
	}
	if len(suite.Vectors) == 0 {
		return errors.New("vector suite must contain at least one vector")
	}
	seenIDs := make(map[string]struct{}, len(suite.Vectors))
	for i, v := range suite.Vectors {
		if strings.TrimSpace(v.ID) == "" {
			return fmt.Errorf("vectors[%d]: missing id", i)
		}
		if _, dup := seenIDs[v.ID]; dup {
			return fmt.Errorf("vectors[%d]: duplicate vector id %q", i, v.ID)
		}
		seenIDs[v.ID] = struct{}{}

		if strings.TrimSpace(v.Description) == "" {
			return fmt.Errorf("vector %q: description is required", v.ID)
		}
		if v.Expect.Outcome != "ok" && v.Expect.Outcome != "error" {
			return fmt.Errorf("vector %q: invalid expect.outcome %q (expected ok or error)", v.ID, v.Expect.Outcome)
		}
		switch v.Kind {
		case "health":
			if v.HTTPMethod == "" || v.Path == "" {
				return fmt.Errorf("vector %q (health): http_method and path are required", v.ID)
			}
			if v.Expect.Status <= 0 {
				return fmt.Errorf("vector %q (health): expect.status must be positive", v.ID)
			}
			if v.Expect.Outcome == "ok" {
				if v.Expect.Status != http.StatusOK {
					return fmt.Errorf("vector %q (health): ok outcome requires status 200", v.ID)
				}
				if v.Expect.Code != nil || v.Expect.Message != nil || len(v.Expect.Result) > 0 || len(v.Expect.Details) > 0 {
					return fmt.Errorf("vector %q (health): error or result expectation fields are not valid when outcome is ok", v.ID)
				}
			}
			if v.Expect.Outcome == "error" {
				if v.Expect.Status == http.StatusOK {
					return fmt.Errorf("vector %q (health): error outcome must not use status 200", v.ID)
				}
				if len(v.Expect.Result) > 0 {
					return fmt.Errorf("vector %q (health): expect.result is not valid when outcome is error", v.ID)
				}
				if v.Expect.Code == nil || strings.TrimSpace(*v.Expect.Code) == "" {
					return fmt.Errorf("vector %q (health): expect.code is required for error outcome", v.ID)
				}
			}
			if v.PeerFault != nil {
				return fmt.Errorf("vector %q (health): peer_fault is only valid on call vectors", v.ID)
			}
			if v.Method != "" || v.Args != nil || v.Expect.Timeout || v.Expect.Category != "" {
				return fmt.Errorf("vector %q (health): call-only fields are not valid on health vectors", v.ID)
			}
		case "server-raw":
			if v.RepeatBodyBytes < 0 {
				return fmt.Errorf("vector %q: repeat_body_bytes must be nonnegative", v.ID)
			}
			if v.PadBodyToBytes != nil && *v.PadBodyToBytes < len(v.RawBody) {
				return fmt.Errorf("vector %q: pad_body_to_bytes is shorter than the UTF-8 raw_body", v.ID)
			}
			if v.HTTPMethod == "" || v.Path == "" {
				return fmt.Errorf("vector %q (server-raw): http_method and path are required", v.ID)
			}
			if v.Expect.Status <= 0 {
				return fmt.Errorf("vector %q (server-raw): expect.status must be positive", v.ID)
			}
			if v.Expect.Outcome == "ok" {
				if v.Expect.Status != http.StatusOK {
					return fmt.Errorf("vector %q (server-raw): ok outcome requires status 200", v.ID)
				}
				if v.Expect.Code != nil || v.Expect.Message != nil || len(v.Expect.Details) > 0 {
					return fmt.Errorf("vector %q (server-raw): error expectation fields are not valid when outcome is ok", v.ID)
				}
			} else {
				if len(v.Expect.Result) > 0 {
					return fmt.Errorf("vector %q (server-raw): expect.result is not valid when outcome is error", v.ID)
				}
				if v.Expect.Code == nil || strings.TrimSpace(*v.Expect.Code) == "" {
					return fmt.Errorf("vector %q (server-raw): expect.code is required for error outcome", v.ID)
				}
			}
			if v.PeerFault != nil {
				return fmt.Errorf("vector %q (server-raw): peer_fault is only valid on call vectors", v.ID)
			}
			if v.Method != "" || v.Args != nil || v.Expect.Timeout || v.Expect.Category != "" {
				return fmt.Errorf("vector %q (server-raw): call-only fields are not valid on server-raw vectors", v.ID)
			}
		case "call":
			if v.Method == "" {
				return fmt.Errorf("vector %q (call): method is required", v.ID)
			}
			if v.Args == nil {
				return fmt.Errorf("vector %q (call): args object is required", v.ID)
			}
			if v.HTTPMethod != "" || v.Path != "" || v.RawBody != "" || v.RepeatBodyBytes != 0 {
				return fmt.Errorf("vector %q (call): raw HTTP fields are not valid on call vectors", v.ID)
			}
			if v.Expect.Outcome == "ok" {
				if len(v.Expect.Result) == 0 {
					return fmt.Errorf("vector %q (call): expect.result is required when outcome is ok", v.ID)
				}
				if v.Expect.Category != "" || v.Expect.Code != nil || v.Expect.Message != nil || v.Expect.Status != 0 || v.Expect.Timeout || len(v.Expect.Details) > 0 {
					return fmt.Errorf("vector %q (call): error expectation fields are not valid when outcome is ok", v.ID)
				}
			} else {
				if len(v.Expect.Result) > 0 {
					return fmt.Errorf("vector %q (call): expect.result is not valid when outcome is error", v.ID)
				}
				switch v.Expect.Category {
				case "remote":
					if v.Expect.Code == nil || strings.TrimSpace(*v.Expect.Code) == "" {
						return fmt.Errorf("vector %q (call): remote error requires expect.code", v.ID)
					}
					if v.Expect.Status != 0 && v.Expect.Status != http.StatusOK {
						return fmt.Errorf("vector %q (call): remote error must use status 200 (or omit status), got %d", v.ID, v.Expect.Status)
					}
					if v.Expect.Timeout {
						return fmt.Errorf("vector %q (call): expect.timeout is only valid for transport category", v.ID)
					}
				case "auth":
					if v.Expect.Status != 0 && v.Expect.Status != http.StatusUnauthorized {
						return fmt.Errorf("vector %q (call): auth error must use status 401 (or omit status), got %d", v.ID, v.Expect.Status)
					}
					if v.Expect.Timeout {
						return fmt.Errorf("vector %q (call): expect.timeout is only valid for transport category", v.ID)
					}
				case "contract":
					if v.Expect.Status != 0 && v.Expect.Status != http.StatusBadRequest && v.Expect.Status != http.StatusNotFound && v.Expect.Status != http.StatusRequestEntityTooLarge {
						return fmt.Errorf("vector %q (call): contract error must use status 400, 404, or 413 (or omit status), got %d", v.ID, v.Expect.Status)
					}
					if v.Expect.Timeout {
						return fmt.Errorf("vector %q (call): expect.timeout is only valid for transport category", v.ID)
					}
				case "transport":
					if v.Expect.Timeout {
						if v.TimeoutMS <= 0 {
							return fmt.Errorf("vector %q (call): expect.timeout requires positive timeout_ms", v.ID)
						}
						if v.Expect.Status != 0 {
							return fmt.Errorf("vector %q (call): expect.timeout must not set expect.status", v.ID)
						}
					}
				default:
					return fmt.Errorf("vector %q (call): invalid or missing expect.category %q (expected remote, contract, auth, or transport)", v.ID, v.Expect.Category)
				}
			}
			if v.PeerFault != nil {
				omitted := map[string]bool{}
				for _, name := range v.PeerFault.OmitHeaders {
					if v.PeerFault.Type != "raw_response" || (!strings.EqualFold(name, "Content-Type") && !strings.EqualFold(name, wire.HeaderWireVersion)) {
						return fmt.Errorf("vector %q: omit_headers only accepts Wire 2 response headers on raw_response faults", v.ID)
					}
					omitted[strings.ToLower(name)] = true
				}
				for _, hf := range v.PeerFault.Headers {
					if v.PeerFault.Type != "raw_response" || (!strings.EqualFold(hf.Name, "Content-Type") && !strings.EqualFold(hf.Name, wire.HeaderWireVersion)) {
						return fmt.Errorf("vector %q: headers only accepts Wire 2 response headers on raw_response faults", v.ID)
					}
					if strings.ContainsAny(hf.Name+hf.Value, "\r\n") {
						return fmt.Errorf("vector %q: header name and value must not contain CR or LF", v.ID)
					}
					if omitted[strings.ToLower(hf.Name)] {
						return fmt.Errorf("vector %q: header %q cannot appear in both headers and omit_headers", v.ID, hf.Name)
					}
				}
				if v.PeerFault.RawBodyBase64 != nil {
					if v.PeerFault.Type != "raw_response" {
						return fmt.Errorf("vector %q: raw_body_base64 is only valid on raw_response faults", v.ID)
					}
					if _, err := base64.StdEncoding.Strict().DecodeString(*v.PeerFault.RawBodyBase64); err != nil {
						return fmt.Errorf("vector %q: invalid peer_fault.raw_body_base64: %w", v.ID, err)
					}
				}
				if v.PeerFault.DeclaredContentLength != nil {
					if v.PeerFault.Type != "raw_response" {
						return fmt.Errorf("vector %q: declared_content_length is only valid on raw_response faults", v.ID)
					}
					bodyBytes, _ := rawFaultBodyBytes(v.PeerFault)
					if *v.PeerFault.DeclaredContentLength <= len(bodyBytes) {
						return fmt.Errorf("vector %q: declared_content_length (%d) must be greater than body length (%d)", v.ID, *v.PeerFault.DeclaredContentLength, len(bodyBytes))
					}
				}
				switch v.PeerFault.Type {
				case "http_error":
					if v.PeerFault.Status <= 0 {
						return fmt.Errorf("vector %q: peer_fault http_error requires positive status", v.ID)
					}
				case "malformed_json":
					// valid
				case "raw_response":
					if v.PeerFault.Location != "" && (v.PeerFault.Status < 300 || v.PeerFault.Status >= 400) {
						return fmt.Errorf("vector %q: peer_fault raw_response location requires 3xx status", v.ID)
					}
				case "redirect":
					if v.PeerFault.Status < 300 || v.PeerFault.Status >= 400 || v.PeerFault.Location == "" {
						return fmt.Errorf("vector %q: peer_fault redirect requires 3xx status and location", v.ID)
					}
				case "hang_ms":
					if v.PeerFault.MS <= 0 {
						return fmt.Errorf("vector %q: peer_fault hang_ms requires positive ms", v.ID)
					}
				default:
					return fmt.Errorf("vector %q: unknown peer_fault.type %q", v.ID, v.PeerFault.Type)
				}
			}
		default:
			return fmt.Errorf("vector %q: unknown kind %q (expected health, server-raw, or call)", v.ID, v.Kind)
		}
	}
	return nil
}

// RunGoClientDriver runs the reference Go Wire 2 client over all selected call vectors
// and emits JSONL DriverOutcome lines to out.
func RunGoClientDriver(baseURL, vectorsPath string, skipFaults, skipForward bool, out io.Writer) error {
	return RunGoClientDriverAs(baseURL, vectorsPath, InterfaceName, skipFaults, skipForward, out)
}

// RunGoClientDriverAs is RunGoClientDriver sending ifaceHeader as
// X-Caravan-Rpc-Interface: "Conformance" for the bare run, or the caller's
// identity "Conformance@<M.n.p>" in the described run.
func RunGoClientDriverAs(baseURL, vectorsPath, ifaceHeader string, skipFaults, skipForward bool, out io.Writer) error {
	suite, err := LoadVectorSuite(vectorsPath)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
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
		token := suite.SharedToken
		if v.Token != nil {
			token = *v.Token
		}
		timeout := wire.DefaultClientTimeout
		if v.TimeoutMS > 0 {
			timeout = time.Duration(v.TimeoutMS) * time.Millisecond
		}
		client := wire.NewClient(wire.ClientConfig{
			BaseURL: baseURL,
			Token:   token,
			Timeout: timeout,
		})
		ctx := context.Background()
		if v.Trace != nil {
			ctx = wire.WithTraceContext(ctx, *v.Trace)
		}
		callArgs := make(map[string]any, len(v.Args))
		omit := make(map[string]struct{}, len(v.OmitArgs))
		for _, k := range v.OmitArgs {
			omit[k] = struct{}{}
		}
		for k, val := range v.Args {
			if _, skip := omit[k]; !skip {
				callArgs[k] = val
			}
		}
		var resultRaw json.RawMessage
		err := client.Call(ctx, InterfaceName, ifaceHeader, v.Method, callArgs, &resultRaw)
		var outcome DriverOutcome
		if err == nil {
			outcome = DriverOutcome{
				ID:      v.ID,
				Outcome: "ok",
				Result:  resultRaw,
			}
		} else {
			outcome = classifyWireError(v.ID, err)
		}
		if err := enc.Encode(outcome); err != nil {
			return err
		}
	}
	return nil
}

func classifyWireError(id string, err error) DriverOutcome {
	var rem *wire.RemoteError
	if errors.As(err, &rem) {
		return DriverOutcome{
			ID:       id,
			Outcome:  "error",
			Category: "remote",
			Status:   http.StatusOK,
			Code:     rem.Code,
			Message:  rem.Message,
			Details:  rem.Details,
		}
	}
	var authErr *wire.AuthError
	if errors.As(err, &authErr) {
		return DriverOutcome{
			ID:       id,
			Outcome:  "error",
			Category: "auth",
			Status:   authErr.Status,
			Code:     authErr.Code,
			Message:  authErr.Message,
		}
	}
	var conErr *wire.ContractError
	if errors.As(err, &conErr) {
		return DriverOutcome{
			ID:       id,
			Outcome:  "error",
			Category: "contract",
			Status:   conErr.Status,
			Code:     conErr.Code,
			Message:  conErr.Message,
		}
	}
	var trErr *wire.TransportError
	if errors.As(err, &trErr) {
		return DriverOutcome{
			ID:       id,
			Outcome:  "error",
			Category: "transport",
			Status:   trErr.Status,
			Code:     trErr.Code,
			Message:  trErr.Message,
		}
	}
	return DriverOutcome{
		ID:       id,
		Outcome:  "error",
		Category: "transport",
		Message:  strings.TrimSpace(err.Error()),
	}
}

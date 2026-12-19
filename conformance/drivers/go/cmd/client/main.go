package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulxiep/caravan/conformance/drivers/go/callers/v1_1_0"
	"github.com/paulxiep/caravan/conformance/drivers/go/callers/v1_2_0"
	"github.com/paulxiep/caravan/conformance/drivers/go/callers/v1_3_0"
	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
)

type wireEchoScalars struct {
	S     string  `json:"s"`
	N     int64   `json:"n"`
	F     float64 `json:"f"`
	Flag  bool    `json:"flag"`
	Maybe *string `json:"maybe"`
}

type wireEchoOptional struct {
	Req   string  `json:"req"`
	Label string  `json:"label"`
	Tag   *string `json:"tag"`
	Count int64   `json:"count"`
}

type wireBinaryRecord struct {
	Name    string  `json:"name"`
	Payload string  `json:"payload"`
	Note    *string `json:"note"`
}

type wireEchoCollections struct {
	Items  []string         `json:"items"`
	Counts map[string]int64 `json:"counts"`
	Mode   string           `json:"mode"`
	Record wireBinaryRecord `json:"record"`
}

type wireForwardedTrace struct {
	Traceparent string `json:"traceparent"`
	Tracestate  string `json:"tracestate"`
	Text        string `json:"text"`
}

type wireTraceReport struct {
	Traceparent string              `json:"traceparent"`
	Tracestate  string              `json:"tracestate"`
	Forwarded   *wireForwardedTrace `json:"forwarded"`
}

type wireCardDeclinedDetails struct {
	Field     string `json:"field"`
	Retryable bool   `json:"retryable"`
}

type inputBinaryRecord struct {
	Name    string     `json:"name"`
	Payload wire.Bytes `json:"payload"`
	Note    *string    `json:"note"`
}

func normalizeVersionFromDir(dir string) string {
	base := filepath.Base(filepath.Clean(dir))
	if strings.HasPrefix(base, "v") {
		return strings.ReplaceAll(strings.TrimPrefix(base, "v"), "_", ".")
	}
	return base
}

func isNullJSON(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func argRaw(args map[string]json.RawMessage, omit map[string]bool, name string) (json.RawMessage, bool) {
	if omit[name] {
		return nil, false
	}
	raw, ok := args[name]
	return raw, ok
}

func decodeArg[T any](args map[string]json.RawMessage, omit map[string]bool, name string) (T, error) {
	var zero T
	raw, ok := argRaw(args, omit, name)
	if !ok {
		return zero, fmt.Errorf("missing argument %q", name)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, fmt.Errorf("decode argument %q: %w", name, err)
	}
	return out, nil
}

func decodeOptArg[T any](args map[string]json.RawMessage, omit map[string]bool, name string) (caravanrpc.Opt[T], error) {
	raw, ok := argRaw(args, omit, name)
	if !ok {
		return caravanrpc.Opt[T]{}, nil
	}
	var val T
	if err := json.Unmarshal(raw, &val); err != nil {
		return caravanrpc.Opt[T]{}, fmt.Errorf("decode argument %q: %w", name, err)
	}
	return caravanrpc.Some(val), nil
}

func decodeOptNullString(args map[string]json.RawMessage, omit map[string]bool, name string) (caravanrpc.OptNull[string], error) {
	raw, ok := argRaw(args, omit, name)
	if !ok {
		return caravanrpc.OptNull[string]{}, nil
	}
	if isNullJSON(raw) {
		return caravanrpc.Null[string](), nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return caravanrpc.OptNull[string]{}, fmt.Errorf("decode argument %q: %w", name, err)
	}
	return caravanrpc.Value(s), nil
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilCounts(m map[string]int64) map[string]int64 {
	if m == nil {
		return map[string]int64{}
	}
	return m
}

func marshalResult(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

func boolPtr(b bool) *bool {
	return &b
}

func cleanDetails(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return trimmed
}

func classifyError(id string, err error) peer.DriverOutcome {
	var cd12 *v1_2_0.CardDeclined
	if errors.As(err, &cd12) {
		det, _ := marshalResult(wireCardDeclinedDetails{
			Field:     cd12.Details.Field,
			Retryable: cd12.Details.Retryable,
		})
		return peer.DriverOutcome{
			ID:       id,
			Outcome:  "error",
			Category: "remote",
			Status:   http.StatusOK,
			Code:     "CardDeclined",
			Message:  cd12.Message,
			Details:  det,
			Declared: boolPtr(true),
		}
	}
	var le12 *v1_2_0.LimitExceeded
	if errors.As(err, &le12) {
		return peer.DriverOutcome{
			ID:       id,
			Outcome:  "error",
			Category: "remote",
			Status:   http.StatusOK,
			Code:     "LimitExceeded",
			Message:  le12.Message,
			Declared: boolPtr(true),
		}
	}
	var cd13 *v1_3_0.CardDeclined
	if errors.As(err, &cd13) {
		det, _ := marshalResult(wireCardDeclinedDetails{
			Field:     cd13.Details.Field,
			Retryable: cd13.Details.Retryable,
		})
		return peer.DriverOutcome{
			ID:       id,
			Outcome:  "error",
			Category: "remote",
			Status:   http.StatusOK,
			Code:     "CardDeclined",
			Message:  cd13.Message,
			Details:  det,
			Declared: boolPtr(true),
		}
	}
	var le13 *v1_3_0.LimitExceeded
	if errors.As(err, &le13) {
		return peer.DriverOutcome{
			ID:       id,
			Outcome:  "error",
			Category: "remote",
			Status:   http.StatusOK,
			Code:     "LimitExceeded",
			Message:  le13.Message,
			Declared: boolPtr(true),
		}
	}
	var rem *caravanrpc.RemoteError
	if errors.As(err, &rem) {
		return peer.DriverOutcome{
			ID:       id,
			Outcome:  "error",
			Category: "remote",
			Status:   http.StatusOK,
			Code:     rem.Code,
			Message:  rem.Message,
			Details:  cleanDetails(rem.Details),
			Declared: boolPtr(false),
		}
	}
	var authErr *caravanrpc.AuthError
	if errors.As(err, &authErr) {
		return peer.DriverOutcome{
			ID:       id,
			Outcome:  "error",
			Category: "auth",
			Status:   authErr.Status,
			Code:     authErr.Code,
			Message:  authErr.Message,
		}
	}
	var conErr *caravanrpc.ContractError
	if errors.As(err, &conErr) {
		return peer.DriverOutcome{
			ID:       id,
			Outcome:  "error",
			Category: "contract",
			Status:   conErr.Status,
			Code:     conErr.Code,
			Message:  conErr.Message,
		}
	}
	var trErr *caravanrpc.TransportError
	if errors.As(err, &trErr) {
		return peer.DriverOutcome{
			ID:       id,
			Outcome:  "error",
			Category: "transport",
			Status:   trErr.Status,
			Code:     trErr.Code,
			Message:  trErr.Message,
		}
	}
	return peer.DriverOutcome{
		ID:       id,
		Outcome:  "error",
		Category: "transport",
		Status:   0,
		Code:     "",
		Message:  strings.TrimSpace(err.Error()),
	}
}

func runV110(ctx context.Context, targetURL, token string, timeout time.Duration, v peer.Vector, omit map[string]bool) (json.RawMessage, error) {
	c, err := caravanrpc.ClientOn(
		caravanrpc.NewRuntime(),
		v1_1_0.ConformanceCaller,
		caravanrpc.WithClientURL(targetURL),
		caravanrpc.WithClientToken(token),
		caravanrpc.WithClientTimeout(timeout),
	)
	if err != nil {
		return nil, err
	}
	switch v.Method {
	case "ping":
		if err := c.Ping(ctx); err != nil {
			return nil, err
		}
		return json.RawMessage("null"), nil
	case "echo_scalars":
		s, err := decodeArg[string](v.Args, omit, "s")
		if err != nil {
			return nil, err
		}
		n, err := decodeArg[int64](v.Args, omit, "n")
		if err != nil {
			return nil, err
		}
		f, err := decodeArg[float64](v.Args, omit, "f")
		if err != nil {
			return nil, err
		}
		flagVal, err := decodeArg[bool](v.Args, omit, "flag")
		if err != nil {
			return nil, err
		}
		maybe, err := decodeArg[*string](v.Args, omit, "maybe")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoScalars(ctx, v1_1_0.EchoScalarsArgs{S: s, N: n, F: f, Flag: flagVal, Maybe: maybe})
		if err != nil {
			return nil, err
		}
		return marshalResult(wireEchoScalars{S: res.S, N: res.N, F: res.F, Flag: res.Flag, Maybe: res.Maybe})
	case "echo_optional":
		req, err := decodeArg[string](v.Args, omit, "req")
		if err != nil {
			return nil, err
		}
		label, err := decodeOptArg[string](v.Args, omit, "label")
		if err != nil {
			return nil, err
		}
		tag, err := decodeOptNullString(v.Args, omit, "tag")
		if err != nil {
			return nil, err
		}
		count, err := decodeOptArg[int64](v.Args, omit, "count")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoOptional(ctx, v1_1_0.EchoOptionalArgs{Req: req, Label: label, Tag: tag, Count: count})
		if err != nil {
			return nil, err
		}
		return marshalResult(wireEchoOptional{Req: res.Req, Label: res.Label, Tag: res.Tag, Count: res.Count})
	case "echo_bytes":
		data, err := decodeArg[wire.Bytes](v.Args, omit, "data")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoBytes(ctx, v1_1_0.EchoBytesArgs{Data: []byte(data)})
		if err != nil {
			return nil, err
		}
		return marshalResult(wire.EncodeBytes(res))
	case "echo_collections":
		items, err := decodeArg[[]string](v.Args, omit, "items")
		if err != nil {
			return nil, err
		}
		counts, err := decodeArg[map[string]int64](v.Args, omit, "counts")
		if err != nil {
			return nil, err
		}
		mode, err := decodeArg[string](v.Args, omit, "mode")
		if err != nil {
			return nil, err
		}
		rec, err := decodeArg[inputBinaryRecord](v.Args, omit, "record")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoCollections(ctx, v1_1_0.EchoCollectionsArgs{
			Items:  nonNilStrings(items),
			Counts: nonNilCounts(counts),
			Mode:   v1_1_0.Mode(mode),
			Record: v1_1_0.BinaryRecord{Name: rec.Name, Payload: []byte(rec.Payload), Note: rec.Note},
		})
		if err != nil {
			return nil, err
		}
		return marshalResult(wireEchoCollections{
			Items:  nonNilStrings(res.Items),
			Counts: nonNilCounts(res.Counts),
			Mode:   string(res.Mode),
			Record: wireBinaryRecord{Name: res.Record.Name, Payload: wire.EncodeBytes(res.Record.Payload), Note: res.Record.Note},
		})
	case "fail_logical":
		code, err := decodeArg[string](v.Args, omit, "code")
		if err != nil {
			return nil, err
		}
		msg, err := decodeArg[string](v.Args, omit, "message")
		if err != nil {
			return nil, err
		}
		res, err := c.FailLogical(ctx, v1_1_0.FailLogicalArgs{Code: code, Message: msg})
		if err != nil {
			return nil, err
		}
		return marshalResult(res)
	case "async_echo":
		text, err := decodeArg[string](v.Args, omit, "text")
		if err != nil {
			return nil, err
		}
		delayMs, err := decodeOptArg[int64](v.Args, omit, "delay_ms")
		if err != nil {
			return nil, err
		}
		res, err := c.AsyncEcho(ctx, v1_1_0.AsyncEchoArgs{Text: text, DelayMs: delayMs})
		if err != nil {
			return nil, err
		}
		return marshalResult(res)
	case "echo_trace":
		forward, err := decodeOptArg[bool](v.Args, omit, "forward")
		if err != nil {
			return nil, err
		}
		text, err := decodeOptArg[string](v.Args, omit, "text")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoTrace(ctx, v1_1_0.EchoTraceArgs{Forward: forward, Text: text})
		if err != nil {
			return nil, err
		}
		var fwd *wireForwardedTrace
		if res.Forwarded != nil {
			fwd = &wireForwardedTrace{
				Traceparent: res.Forwarded.Traceparent,
				Tracestate:  res.Forwarded.Tracestate,
				Text:        res.Forwarded.Text,
			}
		}
		return marshalResult(wireTraceReport{Traceparent: res.Traceparent, Tracestate: res.Tracestate, Forwarded: fwd})
	default:
		return nil, &caravanrpc.ContractError{Status: 0, Code: wire.CodeUnknownMethod, Message: fmt.Sprintf("unknown method %q", v.Method)}
	}
}

func runV120(ctx context.Context, targetURL, token string, timeout time.Duration, v peer.Vector, omit map[string]bool) (json.RawMessage, error) {
	c, err := caravanrpc.ClientOn(
		caravanrpc.NewRuntime(),
		v1_2_0.ConformanceCaller,
		caravanrpc.WithClientURL(targetURL),
		caravanrpc.WithClientToken(token),
		caravanrpc.WithClientTimeout(timeout),
	)
	if err != nil {
		return nil, err
	}
	switch v.Method {
	case "ping":
		if err := c.Ping(ctx); err != nil {
			return nil, err
		}
		return json.RawMessage("null"), nil
	case "echo_scalars":
		s, err := decodeArg[string](v.Args, omit, "s")
		if err != nil {
			return nil, err
		}
		n, err := decodeArg[int64](v.Args, omit, "n")
		if err != nil {
			return nil, err
		}
		f, err := decodeArg[float64](v.Args, omit, "f")
		if err != nil {
			return nil, err
		}
		flagVal, err := decodeArg[bool](v.Args, omit, "flag")
		if err != nil {
			return nil, err
		}
		maybe, err := decodeArg[*string](v.Args, omit, "maybe")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoScalars(ctx, v1_2_0.EchoScalarsArgs{S: s, N: n, F: f, Flag: flagVal, Maybe: maybe})
		if err != nil {
			return nil, err
		}
		return marshalResult(wireEchoScalars{S: res.S, N: res.N, F: res.F, Flag: res.Flag, Maybe: res.Maybe})
	case "echo_optional":
		req, err := decodeArg[string](v.Args, omit, "req")
		if err != nil {
			return nil, err
		}
		label, err := decodeOptArg[string](v.Args, omit, "label")
		if err != nil {
			return nil, err
		}
		tag, err := decodeOptNullString(v.Args, omit, "tag")
		if err != nil {
			return nil, err
		}
		count, err := decodeOptArg[int64](v.Args, omit, "count")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoOptional(ctx, v1_2_0.EchoOptionalArgs{Req: req, Label: label, Tag: tag, Count: count})
		if err != nil {
			return nil, err
		}
		return marshalResult(wireEchoOptional{Req: res.Req, Label: res.Label, Tag: res.Tag, Count: res.Count})
	case "echo_bytes":
		data, err := decodeArg[wire.Bytes](v.Args, omit, "data")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoBytes(ctx, v1_2_0.EchoBytesArgs{Data: []byte(data)})
		if err != nil {
			return nil, err
		}
		return marshalResult(wire.EncodeBytes(res))
	case "echo_collections":
		items, err := decodeArg[[]string](v.Args, omit, "items")
		if err != nil {
			return nil, err
		}
		counts, err := decodeArg[map[string]int64](v.Args, omit, "counts")
		if err != nil {
			return nil, err
		}
		mode, err := decodeArg[string](v.Args, omit, "mode")
		if err != nil {
			return nil, err
		}
		rec, err := decodeArg[inputBinaryRecord](v.Args, omit, "record")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoCollections(ctx, v1_2_0.EchoCollectionsArgs{
			Items:  nonNilStrings(items),
			Counts: nonNilCounts(counts),
			Mode:   v1_2_0.Mode(mode),
			Record: v1_2_0.BinaryRecord{Name: rec.Name, Payload: []byte(rec.Payload), Note: rec.Note},
		})
		if err != nil {
			return nil, err
		}
		return marshalResult(wireEchoCollections{
			Items:  nonNilStrings(res.Items),
			Counts: nonNilCounts(res.Counts),
			Mode:   string(res.Mode),
			Record: wireBinaryRecord{Name: res.Record.Name, Payload: wire.EncodeBytes(res.Record.Payload), Note: res.Record.Note},
		})
	case "fail_logical":
		code, err := decodeArg[string](v.Args, omit, "code")
		if err != nil {
			return nil, err
		}
		msg, err := decodeArg[string](v.Args, omit, "message")
		if err != nil {
			return nil, err
		}
		withDetails, err := decodeOptArg[bool](v.Args, omit, "with_details")
		if err != nil {
			return nil, err
		}
		res, err := c.FailLogical(ctx, v1_2_0.FailLogicalArgs{Code: code, Message: msg, WithDetails: withDetails})
		if err != nil {
			return nil, err
		}
		return marshalResult(res)
	case "async_echo":
		text, err := decodeArg[string](v.Args, omit, "text")
		if err != nil {
			return nil, err
		}
		delayMs, err := decodeOptArg[int64](v.Args, omit, "delay_ms")
		if err != nil {
			return nil, err
		}
		res, err := c.AsyncEcho(ctx, v1_2_0.AsyncEchoArgs{Text: text, DelayMs: delayMs})
		if err != nil {
			return nil, err
		}
		return marshalResult(res)
	case "echo_trace":
		forward, err := decodeOptArg[bool](v.Args, omit, "forward")
		if err != nil {
			return nil, err
		}
		text, err := decodeOptArg[string](v.Args, omit, "text")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoTrace(ctx, v1_2_0.EchoTraceArgs{Forward: forward, Text: text})
		if err != nil {
			return nil, err
		}
		var fwd *wireForwardedTrace
		if res.Forwarded != nil {
			fwd = &wireForwardedTrace{
				Traceparent: res.Forwarded.Traceparent,
				Tracestate:  res.Forwarded.Tracestate,
				Text:        res.Forwarded.Text,
			}
		}
		return marshalResult(wireTraceReport{Traceparent: res.Traceparent, Tracestate: res.Tracestate, Forwarded: fwd})
	default:
		return nil, &caravanrpc.ContractError{Status: 0, Code: wire.CodeUnknownMethod, Message: fmt.Sprintf("unknown method %q", v.Method)}
	}
}

func runV130(ctx context.Context, targetURL, token string, timeout time.Duration, v peer.Vector, omit map[string]bool) (json.RawMessage, error) {
	c, err := caravanrpc.ClientOn(
		caravanrpc.NewRuntime(),
		v1_3_0.ConformanceCaller,
		caravanrpc.WithClientURL(targetURL),
		caravanrpc.WithClientToken(token),
		caravanrpc.WithClientTimeout(timeout),
	)
	if err != nil {
		return nil, err
	}
	switch v.Method {
	case "ping":
		if err := c.Ping(ctx); err != nil {
			return nil, err
		}
		return json.RawMessage("null"), nil
	case "echo_scalars":
		s, err := decodeArg[string](v.Args, omit, "s")
		if err != nil {
			return nil, err
		}
		n, err := decodeArg[int64](v.Args, omit, "n")
		if err != nil {
			return nil, err
		}
		f, err := decodeArg[float64](v.Args, omit, "f")
		if err != nil {
			return nil, err
		}
		flagVal, err := decodeArg[bool](v.Args, omit, "flag")
		if err != nil {
			return nil, err
		}
		maybe, err := decodeArg[*string](v.Args, omit, "maybe")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoScalars(ctx, v1_3_0.EchoScalarsArgs{S: s, N: n, F: f, Flag: flagVal, Maybe: maybe})
		if err != nil {
			return nil, err
		}
		return marshalResult(wireEchoScalars{S: res.S, N: res.N, F: res.F, Flag: res.Flag, Maybe: res.Maybe})
	case "echo_optional":
		req, err := decodeArg[string](v.Args, omit, "req")
		if err != nil {
			return nil, err
		}
		label, err := decodeOptArg[string](v.Args, omit, "label")
		if err != nil {
			return nil, err
		}
		tag, err := decodeOptNullString(v.Args, omit, "tag")
		if err != nil {
			return nil, err
		}
		count, err := decodeOptArg[int64](v.Args, omit, "count")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoOptional(ctx, v1_3_0.EchoOptionalArgs{Req: req, Label: label, Tag: tag, Count: count})
		if err != nil {
			return nil, err
		}
		return marshalResult(wireEchoOptional{Req: res.Req, Label: res.Label, Tag: res.Tag, Count: res.Count})
	case "echo_bytes":
		data, err := decodeArg[wire.Bytes](v.Args, omit, "data")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoBytes(ctx, v1_3_0.EchoBytesArgs{Data: []byte(data)})
		if err != nil {
			return nil, err
		}
		return marshalResult(wire.EncodeBytes(res))
	case "echo_collections":
		items, err := decodeArg[[]string](v.Args, omit, "items")
		if err != nil {
			return nil, err
		}
		counts, err := decodeArg[map[string]int64](v.Args, omit, "counts")
		if err != nil {
			return nil, err
		}
		mode, err := decodeArg[string](v.Args, omit, "mode")
		if err != nil {
			return nil, err
		}
		rec, err := decodeArg[inputBinaryRecord](v.Args, omit, "record")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoCollections(ctx, v1_3_0.EchoCollectionsArgs{
			Items:  nonNilStrings(items),
			Counts: nonNilCounts(counts),
			Mode:   v1_3_0.Mode(mode),
			Record: v1_3_0.BinaryRecord{Name: rec.Name, Payload: []byte(rec.Payload), Note: rec.Note},
		})
		if err != nil {
			return nil, err
		}
		return marshalResult(wireEchoCollections{
			Items:  nonNilStrings(res.Items),
			Counts: nonNilCounts(res.Counts),
			Mode:   string(res.Mode),
			Record: wireBinaryRecord{Name: res.Record.Name, Payload: wire.EncodeBytes(res.Record.Payload), Note: res.Record.Note},
		})
	case "fail_logical":
		code, err := decodeArg[string](v.Args, omit, "code")
		if err != nil {
			return nil, err
		}
		msg, err := decodeArg[string](v.Args, omit, "message")
		if err != nil {
			return nil, err
		}
		withDetails, err := decodeOptArg[bool](v.Args, omit, "with_details")
		if err != nil {
			return nil, err
		}
		res, err := c.FailLogical(ctx, v1_3_0.FailLogicalArgs{Code: code, Message: msg, WithDetails: withDetails})
		if err != nil {
			return nil, err
		}
		return marshalResult(res)
	case "async_echo":
		text, err := decodeArg[string](v.Args, omit, "text")
		if err != nil {
			return nil, err
		}
		delayMs, err := decodeOptArg[int64](v.Args, omit, "delay_ms")
		if err != nil {
			return nil, err
		}
		suffix, err := decodeOptArg[string](v.Args, omit, "suffix")
		if err != nil {
			return nil, err
		}
		res, err := c.AsyncEcho(ctx, v1_3_0.AsyncEchoArgs{Text: text, DelayMs: delayMs, Suffix: suffix})
		if err != nil {
			return nil, err
		}
		return marshalResult(res)
	case "echo_trace":
		forward, err := decodeOptArg[bool](v.Args, omit, "forward")
		if err != nil {
			return nil, err
		}
		text, err := decodeOptArg[string](v.Args, omit, "text")
		if err != nil {
			return nil, err
		}
		res, err := c.EchoTrace(ctx, v1_3_0.EchoTraceArgs{Forward: forward, Text: text})
		if err != nil {
			return nil, err
		}
		var fwd *wireForwardedTrace
		if res.Forwarded != nil {
			fwd = &wireForwardedTrace{
				Traceparent: res.Forwarded.Traceparent,
				Tracestate:  res.Forwarded.Tracestate,
				Text:        res.Forwarded.Text,
			}
		}
		return marshalResult(wireTraceReport{Traceparent: res.Traceparent, Tracestate: res.Tracestate, Forwarded: fwd})
	default:
		return nil, &caravanrpc.ContractError{Status: 0, Code: wire.CodeUnknownMethod, Message: fmt.Sprintf("unknown method %q", v.Method)}
	}
}

func main() {
	fs := flag.NewFlagSet("conformance-go-client", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		version     string
		callerDir   string
		targetURL   string
		vectorsPath string
		skipFaults  bool
		skipForward bool
	)
	fs.StringVar(&version, "version", "", "caller version: 1.1.0, 1.2.0, or 1.3.0 (default 1.2.0)")
	fs.StringVar(&callerDir, "caller-dir", "", "optional generated caller directory whose basename selects version")
	fs.StringVar(&targetURL, "target-url", "", "target RPC server base URL")
	fs.StringVar(&vectorsPath, "vectors", "", "path to Wire 2 vectors JSON file")
	fs.BoolVar(&skipFaults, "skip-faults", false, "skip vectors with peer_fault")
	fs.BoolVar(&skipForward, "skip-forward", false, "skip vectors requiring a forward peer")

	if err := fs.Parse(os.Args[1:]); err != nil || fs.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "usage: conformance-go-client [--version 1.1.0|1.2.0|1.3.0] [--caller-dir <dir>] --target-url <url> --vectors <file> [--skip-faults] [--skip-forward]")
		os.Exit(2)
	}
	if targetURL == "" || vectorsPath == "" {
		fmt.Fprintln(os.Stderr, "--target-url and --vectors are required")
		os.Exit(2)
	}

	if callerDir != "" {
		dirVer := normalizeVersionFromDir(callerDir)
		if version != "" && version != dirVer {
			fmt.Fprintf(os.Stderr, "--version %q conflicts with --caller-dir %q (%q)\n", version, callerDir, dirVer)
			os.Exit(2)
		}
		version = dirVer
	}
	if version == "" {
		version = "1.2.0"
	}
	switch version {
	case "1.1.0", "1.2.0", "1.3.0":
	default:
		fmt.Fprintf(os.Stderr, "unsupported caller version %q (expected 1.1.0, 1.2.0, or 1.3.0)\n", version)
		os.Exit(2)
	}

	suite, err := peer.LoadVectorSuite(vectorsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load vectors: %v\n", err)
		os.Exit(1)
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)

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
		ctx := context.Background()
		if v.Trace != nil {
			ctx = caravanrpc.WithTraceContext(ctx, *v.Trace)
		}
		omit := make(map[string]bool, len(v.OmitArgs))
		for _, name := range v.OmitArgs {
			omit[name] = true
		}

		var (
			res json.RawMessage
			err error
		)
		switch version {
		case "1.1.0":
			res, err = runV110(ctx, targetURL, token, timeout, v, omit)
		case "1.2.0":
			res, err = runV120(ctx, targetURL, token, timeout, v, omit)
		case "1.3.0":
			res, err = runV130(ctx, targetURL, token, timeout, v, omit)
		}

		var outcome peer.DriverOutcome
		if err == nil {
			outcome = peer.DriverOutcome{
				ID:      v.ID,
				Outcome: "ok",
				Result:  res,
			}
		} else {
			outcome = classifyError(v.ID, err)
		}
		if err := enc.Encode(outcome); err != nil {
			fmt.Fprintf(os.Stderr, "encode outcome: %v\n", err)
			os.Exit(1)
		}
	}
}

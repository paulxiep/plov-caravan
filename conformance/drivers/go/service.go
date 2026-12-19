package godriver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/paulxiep/caravan/conformance/drivers/go/provider"
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
)

type inMainKey struct{}

// MarkInMainContext tags ctx so EchoBytes records when it ran locally inside main.
func MarkInMainContext(ctx context.Context, ranLocal *bool) context.Context {
	return context.WithValue(ctx, inMainKey{}, ranLocal)
}

type service struct {
	onHeld func(context.Context) (string, error)
}

// NewService returns the Go Conformance provider implementation.
// When onHeld is non-nil, AsyncEcho with text == "held" delegates to it.
func NewService(onHeld func(context.Context) (string, error)) provider.ConformanceProvider {
	return &service{onHeld: onHeld}
}

func (s *service) Ping(_ context.Context) error {
	return nil
}

func (s *service) EchoScalars(_ context.Context, args provider.EchoScalarsInput) (provider.EchoScalars, error) {
	return provider.EchoScalars{
		S:     args.S,
		N:     args.N,
		F:     args.F,
		Flag:  args.Flag,
		Maybe: args.Maybe,
	}, nil
}

func (s *service) EchoOptional(_ context.Context, args provider.EchoOptionalInput) (provider.EchoOptional, error) {
	return provider.EchoOptional{
		Req:   args.Req,
		Label: args.Label,
		Tag:   args.Tag,
		Count: args.Count,
	}, nil
}

func (s *service) EchoCollections(_ context.Context, args provider.EchoCollectionsInput) (provider.EchoCollections, error) {
	return provider.EchoCollections{
		Items:  args.Items,
		Counts: args.Counts,
		Mode:   args.Mode,
		Record: args.Record,
	}, nil
}

func (s *service) EchoBytes(ctx context.Context, args provider.EchoBytesInput) ([]byte, error) {
	if p, ok := ctx.Value(inMainKey{}).(*bool); ok && p != nil {
		*p = true
	}
	return args.Data, nil
}

func (s *service) AsyncEcho(ctx context.Context, args provider.AsyncEchoInput) (string, error) {
	if s.onHeld != nil && args.Text == "held" {
		return s.onHeld(ctx)
	}
	if args.DelayMs < 0 {
		return "", &caravanrpc.RemoteError{
			Code:    "ValueError",
			Message: "delay_ms must be non-negative",
		}
	}
	if args.DelayMs > 0 {
		timer := time.NewTimer(time.Duration(args.DelayMs) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return args.Text, nil
}

func (s *service) EchoTrace(ctx context.Context, args provider.EchoTraceInput) (provider.TraceReport, error) {
	tc, _ := caravanrpc.TraceContextFrom(ctx)
	if !args.Forward {
		return provider.TraceReport{
			Traceparent: tc.Traceparent,
			Tracestate:  tc.Tracestate,
			Forwarded:   nil,
		}, nil
	}
	downstreamURL := os.Getenv("CARAVAN_CONFORMANCE_DOWNSTREAM_URL")
	if downstreamURL == "" {
		return provider.TraceReport{}, errors.New("CARAVAN_CONFORMANCE_DOWNSTREAM_URL is not set")
	}
	downstream, err := caravanrpc.ClientOn(
		caravanrpc.NewRuntime(),
		provider.ConformanceWagon,
		caravanrpc.WithClientURL(downstreamURL),
		caravanrpc.WithClientToken(os.Getenv("CARAVAN_RPC_SHARED_SECRET")),
	)
	if err != nil {
		return provider.TraceReport{}, err
	}
	sub, err := downstream.EchoTrace(ctx, provider.EchoTraceArgs{
		Forward: caravanrpc.Some(false),
		Text:    caravanrpc.Some(args.Text),
	})
	if err != nil {
		return provider.TraceReport{}, err
	}
	return provider.TraceReport{
		Traceparent: tc.Traceparent,
		Tracestate:  tc.Tracestate,
		Forwarded: &provider.ForwardedTrace{
			Traceparent: sub.Traceparent,
			Tracestate:  sub.Tracestate,
			Text:        args.Text,
		},
	}, nil
}

func (s *service) FailLogical(_ context.Context, args provider.FailLogicalInput) (string, error) {
	switch {
	case args.Code == "CardDeclined" && args.WithDetails:
		return "", &provider.CardDeclined{
			Message: args.Message,
			Details: provider.CardDeclinedDetails{
				Field:     "amount",
				Retryable: false,
			},
		}
	case args.Code == "LimitExceeded" && !args.WithDetails:
		return "", &provider.LimitExceeded{
			Message: args.Message,
		}
	case args.WithDetails:
		return "", &caravanrpc.RemoteError{
			Code:    args.Code,
			Message: args.Message,
			Details: json.RawMessage(`{"field":"amount","retryable":false}`),
		}
	default:
		return "", &caravanrpc.RemoteError{
			Code:    args.Code,
			Message: args.Message,
		}
	}
}

type listeningEvent struct {
	Event   string `json:"event"`
	Address string `json:"address"`
	Port    int    `json:"port"`
}

// WriteListening writes the server-command / start-up-fixture listening line.
func WriteListening(w io.Writer, h *caravanrpc.ServingHandle) error {
	b, err := json.Marshal(listeningEvent{
		Event:   "listening",
		Address: h.Address(),
		Port:    h.Port(),
	})
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

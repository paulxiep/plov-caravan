package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/paulxiep/caravan/conformance/drivers/go/callers/v1_2_0"
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
)

type okOutcome struct {
	Outcome string `json:"outcome"`
	Result  string `json:"result"`
}

type errOutcome struct {
	Outcome  string `json:"outcome"`
	Category string `json:"category"`
	Status   int    `json:"status"`
	Code     string `json:"code"`
	Message  string `json:"message"`
}

func writeJSONLine(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	if _, err := os.Stdout.Write(append(b, '\n')); err != nil {
		panic(err)
	}
}

func main() {
	if os.Getenv("CARAVAN_RPC_PEER_CONFORMANCE") == "" {
		fmt.Fprintln(os.Stderr, "CARAVAN_RPC_PEER_CONFORMANCE is not set")
		os.Exit(2)
	}

	c, err := caravanrpc.Client(v1_2_0.ConformanceCaller)
	if err != nil {
		var refusal *caravanrpc.StartupRefusal
		if errors.As(err, &refusal) {
			fmt.Fprintln(os.Stderr, refusal.Line)
			os.Exit(2)
		}
		panic(err)
	}

	res, err := c.AsyncEcho(context.Background(), v1_2_0.AsyncEchoArgs{Text: "pong"})
	if err == nil {
		writeJSONLine(okOutcome{Outcome: "ok", Result: res})
		return
	}

	var authErr *caravanrpc.AuthError
	if errors.As(err, &authErr) {
		writeJSONLine(errOutcome{
			Outcome:  "error",
			Category: "auth",
			Status:   authErr.Status,
			Code:     authErr.Code,
			Message:  authErr.Message,
		})
		return
	}
	var conErr *caravanrpc.ContractError
	if errors.As(err, &conErr) {
		writeJSONLine(errOutcome{
			Outcome:  "error",
			Category: "contract",
			Status:   conErr.Status,
			Code:     conErr.Code,
			Message:  conErr.Message,
		})
		return
	}
	var remErr *caravanrpc.RemoteError
	if errors.As(err, &remErr) {
		writeJSONLine(errOutcome{
			Outcome:  "error",
			Category: "remote",
			Status:   http.StatusOK,
			Code:     remErr.Code,
			Message:  remErr.Message,
		})
		return
	}
	var trErr *caravanrpc.TransportError
	if errors.As(err, &trErr) {
		writeJSONLine(errOutcome{
			Outcome:  "error",
			Category: "transport",
			Status:   trErr.Status,
			Code:     trErr.Code,
			Message:  trErr.Message,
		})
		return
	}
	panic(err)
}

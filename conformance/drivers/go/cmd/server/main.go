package main

import (
	"fmt"
	"os"

	godriver "github.com/paulxiep/caravan/conformance/drivers/go"
	"github.com/paulxiep/caravan/conformance/drivers/go/provider"
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
)

func main() {
	if err := caravanrpc.Provide[provider.ConformanceProvider](provider.ConformanceWagon, godriver.NewService(nil)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := caravanrpc.Serve(
		caravanrpc.WithWagons(provider.ConformanceWagon),
		caravanrpc.WithBeforeReady(func(h *caravanrpc.ServingHandle) error {
			return godriver.WriteListening(os.Stdout, h)
		}),
	); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

package main

import (
	"fmt"
	"os"

	caravanrpc "github.com/paulxiep/caravan/rpc/go"

	"example.org/gosdkconsumer/orders"
)

func main() {
	if err := caravanrpc.Provide[orders.BillingProvider](orders.BillingWagon, orders.NewBilling()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := caravanrpc.Serve(caravanrpc.WithWagons(orders.BillingWagon)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

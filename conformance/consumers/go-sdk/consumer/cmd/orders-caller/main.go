package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	caravanrpc "github.com/paulxiep/caravan/rpc/go"

	"example.org/gosdkconsumer/caller"
	"example.org/gosdkconsumer/ordershttp"
)

func main() {
	billing, err := caravanrpc.Client(caller.BillingCaller, caravanrpc.WithClientHTTPClient(ordershttp.BillingHTTPClient()))
	if err != nil {
		var refusal *caravanrpc.StartupRefusal
		if errors.As(err, &refusal) {
			fmt.Fprintln(os.Stderr, refusal.Line)
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	err = ordershttp.ServeOrders(context.Background(), ordershttp.Callers{
		Charge: func(callCtx context.Context, customerID string, amountCents int64, currency *string, signature []byte) (ordershttp.ReceiptResponse, error) {
			args := caller.ChargeArgs{
				CustomerId:  customerID,
				AmountCents: amountCents,
				Signature:   caravanrpc.Some(signature),
			}
			if currency != nil {
				args.Currency = caravanrpc.Some(*currency)
			}
			rcpt, err := billing.Charge(callCtx, args)
			if err != nil {
				var declined *caller.CardDeclined
				if errors.As(err, &declined) {
					return ordershttp.ReceiptResponse{}, &ordershttp.DeclinedError{
						Message: declined.Message,
						Reason:  declined.Details.Reason,
					}
				}
				return ordershttp.ReceiptResponse{}, err
			}
			return ordershttp.ReceiptResponse{
				ID:          rcpt.Id,
				AmountCents: rcpt.AmountCents,
				Document:    rcpt.Document,
				Note:        rcpt.Note,
			}, nil
		},
		Refund: func(callCtx context.Context, receiptID string) error {
			if err := billing.Refund(callCtx, caller.RefundArgs{ReceiptId: receiptID}); err != nil {
				var notFound *caller.NotFound
				if errors.As(err, &notFound) {
					return &ordershttp.NotFoundError{Message: notFound.Message}
				}
				return err
			}
			return nil
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

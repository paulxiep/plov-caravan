package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	caravanrpc "github.com/paulxiep/caravan/rpc/go"

	"example.org/gosdkconsumer/orders"
)

func main() {
	if err := caravanrpc.Provide[orders.BillingProvider](orders.BillingWagon, orders.NewBilling()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	mounted, err := caravanrpc.Mount(orders.BillingWagon)
	if err != nil {
		var refusal *caravanrpc.StartupRefusal
		if errors.As(err, &refusal) {
			fmt.Fprintln(os.Stderr, refusal.Line)
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	appMux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		if r.Method == http.MethodGet && r.URL.Path == "/about" {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "the Billing service\n")
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "no such route\n")
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           mounted.Wrap(appMux),
		ReadHeaderTimeout: 30 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-sigCh:
		mounted.Drain()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		_ = mounted.Close()
		<-errCh
		os.Exit(0)
	case err := <-errCh:
		_ = mounted.Close()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

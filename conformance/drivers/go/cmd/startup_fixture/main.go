package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	godriver "github.com/paulxiep/caravan/conformance/drivers/go"
	"github.com/paulxiep/caravan/conformance/drivers/go/provider"
	_ "github.com/paulxiep/caravan/conformance/drivers/go/unprovided"
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
)

const implRef = "FixtureConformance"

var stdoutMu sync.Mutex

func emitEvent(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	stdoutMu.Lock()
	defer stdoutMu.Unlock()
	_, err = os.Stdout.Write(append(b, '\n'))
	return err
}

func main() {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "startup_fixture panic: %v\n", r)
			os.Exit(1)
		}
	}()

	fs := flag.NewFlagSet("startup_fixture", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		entry      string
		iface      string
		impl       string
		host       string
		portStr    string
		maxBodyStr string
	)
	fs.StringVar(&entry, "entry", "", "entry mode: run, serve, or cli")
	fs.StringVar(&iface, "interface", "", "interface name for cli entry")
	fs.StringVar(&impl, "impl", "", "implementation reference for cli entry")
	fs.StringVar(&host, "host", "", "listen host for cli entry")
	fs.StringVar(&portStr, "port", "", "listen port for cli entry")
	fs.StringVar(&maxBodyStr, "max-body-bytes", "", "max request body bytes for cli entry")

	if err := fs.Parse(os.Args[1:]); err != nil || fs.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "usage: startup_fixture --entry run|serve|cli [--interface Conformance --impl {impl} [--host H] [--port N] [--max-body-bytes N]]")
		os.Exit(64)
	}

	seenFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		seenFlags[f.Name] = true
	})

	releaseReadyCh := make(chan struct{})
	var releaseReadyOnce sync.Once
	releaseHeldCh := make(chan struct{})
	var releaseHeldOnce sync.Once
	mainCtrlCh := make(chan string, 16)

	go func() {
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			switch line {
			case "release-ready":
				releaseReadyOnce.Do(func() { close(releaseReadyCh) })
			case "release-held":
				releaseHeldOnce.Do(func() { close(releaseHeldCh) })
			case "main-return", "main-raise":
				mainCtrlCh <- line
			}
		}
	}()

	onHeld := func(ctx context.Context) (string, error) {
		_ = emitEvent(struct {
			Event  string `json:"event"`
			Method string `json:"method"`
		}{
			Event:  "call-entered",
			Method: "async_echo",
		})
		select {
		case <-releaseHeldCh:
			return "held", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}

	if err := caravanrpc.Provide[provider.ConformanceProvider](provider.ConformanceWagon, godriver.NewService(onHeld)); err != nil {
		fmt.Fprintf(os.Stderr, "startup_fixture: %v\n", err)
		os.Exit(1)
	}

	beforeReady := func(h *caravanrpc.ServingHandle) error {
		stdoutMu.Lock()
		err := godriver.WriteListening(os.Stdout, h)
		stdoutMu.Unlock()
		if err != nil {
			return err
		}
		<-releaseReadyCh
		return nil
	}

	fixtureMain := func(mc *caravanrpc.MainContext) error {
		if err := emitEvent(struct {
			Event string `json:"event"`
		}{Event: "main-entered"}); err != nil {
			return err
		}

		c, err := caravanrpc.Client(provider.ConformanceWagon)
		if err != nil {
			var refusal *caravanrpc.StartupRefusal
			if errors.As(err, &refusal) {
				fmt.Fprintln(os.Stderr, refusal.Line)
				os.Exit(2)
			}
			return err
		}

		var ranLocal bool
		res, err := c.EchoBytes(
			godriver.MarkInMainContext(mc, &ranLocal),
			provider.EchoBytesArgs{Data: []byte("pong")},
		)
		if err != nil {
			return err
		}
		mode := "wire"
		if ranLocal {
			mode = "local"
		}
		if err := emitEvent(struct {
			Event  string `json:"event"`
			Mode   string `json:"mode"`
			Result string `json:"result"`
		}{
			Event:  "main-called",
			Mode:   mode,
			Result: string(res),
		}); err != nil {
			return err
		}

		select {
		case ctrl := <-mainCtrlCh:
			if ctrl == "main-return" {
				return nil
			}
			return errors.New("main raised")
		case <-mc.Done():
			return mc.Err()
		}
	}

	var runErr error
	switch entry {
	case "run":
		runErr = caravanrpc.Run(fixtureMain, caravanrpc.WithRunBeforeReady(beforeReady))
	case "serve":
		runErr = caravanrpc.Serve(
			caravanrpc.WithWagons(provider.ConformanceWagon),
			caravanrpc.WithBeforeReady(beforeReady),
		)
	case "cli":
		if iface != "Conformance" || (impl != "{impl}" && impl != implRef) {
			fmt.Fprintln(os.Stderr, "cli entry requires --interface Conformance --impl {impl}")
			os.Exit(64)
		}
		opts := []caravanrpc.ServeOption{
			caravanrpc.WithWagons(provider.ConformanceWagon),
			caravanrpc.WithBeforeReady(beforeReady),
		}
		if seenFlags["host"] {
			opts = append(opts, caravanrpc.WithHost(host))
		}
		if seenFlags["port"] {
			p, err := strconv.Atoi(portStr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --port %q: %v\n", portStr, err)
				os.Exit(64)
			}
			opts = append(opts, caravanrpc.WithPort(p))
		}
		if seenFlags["max-body-bytes"] {
			n, err := strconv.ParseInt(maxBodyStr, 10, 64)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --max-body-bytes %q: %v\n", maxBodyStr, err)
				os.Exit(64)
			}
			opts = append(opts, caravanrpc.WithServeMaxBodyBytes(n))
		}
		runErr = caravanrpc.Serve(opts...)
	default:
		fmt.Fprintln(os.Stderr, "usage: startup_fixture --entry run|serve|cli [--interface Conformance --impl {impl} [--host H] [--port N] [--max-body-bytes N]]")
		os.Exit(64)
	}

	if runErr != nil {
		fmt.Fprintf(os.Stderr, "startup_fixture: %v\n", runErr)
		os.Exit(1)
	}
}

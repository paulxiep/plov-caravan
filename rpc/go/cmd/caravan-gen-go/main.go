// Command caravan-gen-go generates typed Go Wire 2 RPC bindings from committed
// Caravan `.interface.json` descriptions.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/paulxiep/caravan/rpc/go/internal/codegen"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("caravan-gen-go", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	caller := fs.Bool("caller", false, "emit caller-only bindings (MarkCaller, no provider interface)")
	pkg := fs.String("package", "", "Go package name for generated files")
	check := fs.Bool("check", false, "verify generated files are up to date without writing")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: caravan-gen-go [--caller] [--package <pkg>] [--check] <file.interface.json>...")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return 2
	}
	inputs := fs.Args()
	if len(inputs) == 0 {
		fs.Usage()
		return 2
	}

	if err := codegen.Run(codegen.RunOptions{
		Caller:  *caller,
		Package: *pkg,
		Check:   *check,
		Inputs:  inputs,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "caravan-gen-go: %v\n", err)
		return 1
	}
	return 0
}

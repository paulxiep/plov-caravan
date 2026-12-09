// Command describe checks, formats and digests Caravan interface
// descriptions (wire/interface.md), for authors and implementers with no
// Caravan SDK.
//
//	describe check <file>            exit 0 and "<identity> <digest>", or exit 1 and the diagnostic
//	describe format [--write] <file> the accepted bytes on stdout, or written in place
//	describe digest <file>           the digest of an accepted file
//
// A diagnostic is written to stderr as
// "<file>:<line>:<column>: <rule>: <message> (expected "<text>")".
// Exit status 2 is a usage error or a file that cannot be read or written.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/paulxiep/caravan/conformance/wire/description"
)

const usage = `usage:
  describe check <file>
  describe format [--write] <file>
  describe digest <file>
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	write := false
	if cmd == "format" && rest[0] == "--write" {
		write = true
		rest = rest[1:]
	}
	if len(rest) != 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	path := rest[0]
	switch cmd {
	case "check", "format", "digest":
	default:
		fmt.Fprint(stderr, usage)
		return 2
	}
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "describe: %v\n", err)
		return 2
	}
	switch cmd {
	case "check":
		d, err := description.Read(data)
		if err != nil {
			return report(stderr, path, err)
		}
		return emit(stdout, stderr, []byte(d.Identity()+" "+d.Digest+"\n"))
	case "digest":
		d, err := description.Read(data)
		if err != nil {
			return report(stderr, path, err)
		}
		return emit(stdout, stderr, []byte(d.Digest+"\n"))
	case "format":
		out, err := description.Format(data)
		if err != nil {
			return report(stderr, path, err)
		}
		if !write {
			return emit(stdout, stderr, out)
		}
		if bytes.Equal(out, data) {
			return 0
		}
		info, err := os.Stat(path)
		if err != nil {
			fmt.Fprintf(stderr, "describe: %v\n", err)
			return 2
		}
		if err := os.WriteFile(path, out, info.Mode().Perm()); err != nil {
			fmt.Fprintf(stderr, "describe: %v\n", err)
			return 2
		}
	}
	return 0
}

// emit writes a command's output; a failed write is an I/O error (exit 2).
func emit(stdout, stderr io.Writer, b []byte) int {
	if _, err := stdout.Write(b); err != nil {
		fmt.Fprintf(stderr, "describe: writing output: %v\n", err)
		return 2
	}
	return 0
}

func report(stderr io.Writer, path string, err error) int {
	var d *description.Diagnostic
	if errors.As(err, &d) {
		fmt.Fprintf(stderr, "%s:%s\n", path, d.Error())
		return 1
	}
	fmt.Fprintf(stderr, "describe: %s: %v\n", path, err)
	return 2
}

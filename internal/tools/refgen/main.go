// Command refgen writes the public reference of the definition format, definition-reference.md,
// from the tables that Caravan itself uses: the schema, the table of setting names, the tables of
// what each type of resource and kind of target has, the catalog of diagnostic codes and the
// table of the earlier format. It reads no file, so the reference cannot follow a tree other
// than the one it was built from.
//
// Usage: refgen <directory>
//
// The directory has to exist. The file has LF line ends and the same bytes on each run.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/paulxiep/caravan/schema"
)

// outputName is the file that is written into the directory.
const outputName = "definition-reference.md"

// command is what a reader of the reference runs to write it again.
const command = "go run ./internal/tools/refgen docs"

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: refgen <directory>")
		return 2
	}
	out, err := reference(schema.Definition(), schema.Settings())
	if err == nil {
		err = os.WriteFile(filepath.Join(args[0], outputName), out, 0o644)
	}
	if err != nil {
		fmt.Fprintln(stderr, "refgen:", err)
		return 2
	}
	return 0
}

package main

import (
	"fmt"
	"io"

	"github.com/paulxiep/caravan/internal/diag"
)

// runUnavailable answers for a command that this build does not have. It looks at no argument
// and opens no file.
func runUnavailable(name string, stderr io.Writer) int {
	d := diag.New(diag.CLICommandUnavailable, `"caravan `+name+`" is not available in this build`)
	d.Hint = `"caravan validate" checks a definition, and "caravan spec" shows what one target gets`
	fmt.Fprintln(stderr, d.Text())
	return 1
}

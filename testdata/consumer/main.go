// Command consumer loads a definition through Caravan's public packages, as a
// program outside Caravan would. tools/verify/definition-consumer.sh builds it in a
// module of its own.
//
//	consumer <file>
package main

import (
	"fmt"
	"os"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/definition"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: consumer <file>")
		os.Exit(2)
	}
	data, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	d, diagnostics := caravan.LoadDefinition(caravan.Document{Name: "caravan.yaml", Bytes: data})
	fmt.Print(diagnostics.Text())
	if d == nil {
		os.Exit(1)
	}
	fmt.Println(describe(d))
}

func describe(d *definition.Definition) string {
	at, _ := d.Positions.At("/entries")
	return fmt.Sprintf("%s has %d entries, from line %d of %s", d.Name, len(d.Entries), at.Line, at.File)
}

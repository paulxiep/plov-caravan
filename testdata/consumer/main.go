// Command consumer loads and validates definitions through Caravan's public packages, as a
// program outside Caravan would. tools/verify/definition-consumer.sh builds it in a module of
// its own.
//
//	consumer load <file>   loads a definition
//	consumer validate      compares what is said of a loaded value and of one built in Go
//	consumer watched       validates while any use of a file or of the network ends the process
//	consumer unwatched     does the same with nothing watching
package main

import (
	"fmt"
	"os"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/definition"
)

func main() {
	switch args := os.Args[1:]; {
	case len(args) == 2 && args[0] == "load":
		load(args[1])
	case len(args) == 1 && args[0] == "validate":
		validate()
	case len(args) == 1 && args[0] == "watched":
		watched(true)
	case len(args) == 1 && args[0] == "unwatched":
		watched(false)
	default:
		fmt.Fprintln(os.Stderr, "usage: consumer load <file> | validate | watched | unwatched")
		os.Exit(2)
	}
}

func load(file string) {
	data, err := os.ReadFile(file)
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

// Command consumer lists the wagons of one directory through Caravan's public
// packages, as a program outside Caravan would. Its module requires nothing
// until scenario.sh adds Caravan to a copy of it with `go get`.
//
//	consumer <tree> [dir]
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/wagons"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: consumer <tree> [dir]")
		os.Exit(2)
	}
	var opts wagons.Options
	if len(os.Args) > 2 {
		opts.Dir = os.Args[2]
	}
	record, complete, err := list(os.Args[1], opts)
	if err != nil {
		var refused *caravan.Error
		if errors.As(err, &refused) && refused.Kind == caravan.ErrInvalid {
			fmt.Fprint(os.Stderr, refused.Diagnostics.Text())
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if _, err := os.Stdout.Write(record); err != nil || !complete {
		os.Exit(1)
	}
}

// list returns the record of one directory, and whether it is complete: a
// record that holds an error is not, and a host places nothing from it.
func list(tree string, opts wagons.Options) (record []byte, complete bool, err error) {
	found, diagnostics, err := caravan.ListWagons(context.Background(), os.DirFS(tree), opts)
	if err != nil {
		return nil, false, err
	}
	record, err = wagons.Encode(found)
	return record, !diagnostics.HasErrors(), err
}

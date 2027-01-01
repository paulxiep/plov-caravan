package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/paulxiep/caravan"
)

// during is called from inside Validate. It does nothing, unless a control is built in: then it
// does one thing that must end the process.
var during = func() {}

// asked is a context that calls during when it is asked whether it has ended, which Validate
// does while it works.
type asked struct{ context.Context }

func (c asked) Err() error {
	during()
	return c.Context.Err()
}

// A schedule with a time zone is where a validation would be likely to read a file: Go's own
// time zones are files.
const scheduled = `caravan: "0.1"
name: shop
compose: services.yaml
entries:
  nightly: { path: ./nightly, language: go, triggers: [ { cron: { schedule: "0 3 * * *", path: /run, timezone: ZONE } } ] }
targets:
  local: { runtime: docker-compose }
`

// watched validates two definitions, one with a time zone that exists and one with another.
// With a watch, which then stays for as long as the process lives, a file that is opened or a
// socket that is made ends the process before it can say what it found.
func watched(watching bool) {
	// Everything is loaded before, so that the call is all that is watched.
	var inputs []caravan.Inputs
	for _, zone := range []string{"Asia/Bangkok", "Asia/Nowhere"} {
		text := []byte(strings.Replace(scheduled, "ZONE", zone, 1))
		d, found := caravan.LoadDefinition(caravan.Document{Name: "caravan.yaml", Bytes: text})
		if d == nil {
			fmt.Fprint(os.Stderr, "the definition does not load:\n", found.Text())
			os.Exit(2)
		}
		inputs = append(inputs, caravan.Inputs{
			Definition: d, Compose: &caravan.Document{Name: "services.yaml", Bytes: []byte("services: { nightly: { image: example } }\n")},
		})
	}
	if watching {
		if err := watch(); err != nil {
			fmt.Fprintln(os.Stderr, "the watch cannot be installed:", err)
			os.Exit(3)
		}
	}
	fmt.Println("validating")
	for _, in := range inputs {
		found, err := caravan.Validate(asked{context.Background()}, in)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		for _, d := range found {
			fmt.Println(d.Code, d.Pointer)
		}
	}
	fmt.Println("validated")
}

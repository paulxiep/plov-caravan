package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"

	"github.com/paulxiep/caravan/internal/resolve"
)

const validateUsage = `Usage: caravan validate [--config <file>] [--target <name>] [--json]

Checks a definition: its keys and values, what its parts say of each other, the
compose file, the source tree, and what Caravan does not do on a target. Every
target is checked when none is named. It only reads files: nothing is built,
written or started. "caravan check" is the same command.

  --config <file>   the definition; caravan.yaml when not given
  --target <name>   check this target alone
  --json            print the diagnostics as JSON, {"diagnostics":[...]}
  -h, --help        this help

The compose file is the one that "compose" in the definition names. Without that
key it is looked for beside the definition, as infra/docker-compose.yaml,
docker-compose.yaml or compose.yaml, each also with .yml.

Diagnostics go to standard error, and with --json to standard output.

Exit status: 0 when there is no error, which a warning is not, 1 when there is
one or a file cannot be read, 2 when the command line is invalid.
`

// runValidate implements "caravan validate" and, under its other name, "caravan check".
func runValidate(args []string, stdout, stderr io.Writer) int {
	o, err := parseOptions("validate", args, true)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, validateUsage)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "caravan validate: %v\n\n%s", err, validateUsage)
		return 2
	}
	selected := resolve.EveryTarget()
	if o.target != "" {
		selected = resolve.OneTarget(o.target)
	}
	seen, err := examine(context.Background(), o.config, selected)
	if err == nil {
		err = writeVerdict(stdout, stderr, o, seen)
	}
	if err != nil {
		fmt.Fprintf(stderr, "caravan validate: %v\n", err)
		return 1
	}
	if seen.found.HasErrors() {
		return 1
	}
	return 0
}

func writeVerdict(stdout, stderr io.Writer, o options, seen examined) error {
	if o.json {
		list, err := seen.found.AppendJSON([]byte(`{"diagnostics":`))
		if err != nil {
			return err
		}
		_, err = stdout.Write(append(list, "}\n"...))
		return err
	}
	if _, err := io.WriteString(stderr, seen.found.Text()); err != nil || seen.found.HasErrors() {
		return err
	}
	on := "" // what was asked of one target says nothing of the others
	if o.target != "" {
		on = " on the target " + strconv.Quote(o.target)
	}
	_, err := fmt.Fprintf(stdout, "%s is valid%s\n", o.config, on)
	return err
}

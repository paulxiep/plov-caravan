package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/paulxiep/caravan/internal/resolve"
)

const specUsage = `Usage: caravan spec [--config <file>] [--target <name>]

Prints what one target gets, as JSON: its processes with their settings and
access, its resources, wagons, queue deliveries and secrets. A setting that is a
secret is shown with where its value comes from, and never with the value.

  --config <file>   the definition; caravan.yaml when not given
  --target <name>   the target; when not given the only one, or else the default one
  -h, --help        this help

The keys that "spec" printed in earlier releases are gone. The output may change
until the next version.

Diagnostics go to standard error, and nothing is printed to standard output when
there is an error.

Exit status: 0 when the target is printed, 1 when there is an error or a file
cannot be read, 2 when the command line is invalid.
`

// runSpec implements "caravan spec".
func runSpec(args []string, stdout, stderr io.Writer) int {
	o, err := parseOptions("spec", args, false)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, specUsage)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "caravan spec: %v\n\n%s", err, specUsage)
		return 2
	}
	seen, err := examine(context.Background(), o.config, resolve.OneTarget(o.target))
	if err == nil {
		_, err = io.WriteString(stderr, seen.found.Text())
	}
	if err == nil && !seen.found.HasErrors() {
		err = writeSpec(stdout, seen)
	}
	if err != nil {
		fmt.Fprintf(stderr, "caravan spec: %v\n", err)
		return 1
	}
	if seen.found.HasErrors() {
		return 1
	}
	return 0
}

func writeSpec(w io.Writer, seen examined) error {
	target, ok := seen.result.Sole()
	if !ok {
		return errors.New("the target has no result though nothing was found wrong, which is a fault in Caravan")
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(specOf(seen.definition.Name, target))
}

// The types below are what is printed. specOf names each member it takes from the result of a
// target, so what the result holds besides, such as the value of a secret, cannot reach the
// encoder.
type (
	spec struct {
		Definition named          `json:"definition"`
		Target     specTarget     `json:"target"`
		Units      []specUnit     `json:"units"`
		Resources  []specResource `json:"resources"`
		Seams      []specSeam     `json:"seams"`
		Deliveries []specDelivery `json:"deliveries"`
		Secrets    []specSecret   `json:"secrets"`
	}
	named struct {
		Name string `json:"name"`
	}
	specTarget struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
	}
	specUnit struct {
		Name      string        `json:"name"`
		Kind      string        `json:"kind"`
		Seam      string        `json:"seam,omitempty"`
		Placement string        `json:"placement"`
		CodeSet   *string       `json:"codeSet"`
		Role      string        `json:"role"`
		Settings  []specSetting `json:"settings"`
		Grants    []specGrant   `json:"grants"`
	}
	specSetting struct {
		Name   string   `json:"name"`
		Secret bool     `json:"secret"`
		From   specFrom `json:"from"`
		// Value is what the setting holds, where that is known and "from" does not say it.
		Value *string `json:"value,omitempty"`
	}
	specFrom struct {
		Output  string              `json:"output,omitempty"`
		Literal *string             `json:"literal,omitempty"`
		Peers   map[string]specPeer `json:"peers,omitempty"`
		Secret  string              `json:"secret,omitempty"`
		Caller  bool                `json:"caller,omitempty"`
	}
	specPeer struct {
		Mode    string `json:"mode"`
		Address string `json:"address,omitempty"`
	}
	specGrant struct {
		Resource string `json:"resource"`
		Access   string `json:"access"`
	}
	specResource struct {
		Name        string            `json:"name"`
		Type        string            `json:"type"`
		Variant     string            `json:"variant"`
		Composition string            `json:"composition"`
		Properties  map[string]string `json:"properties"`
	}
	specSeam struct {
		Interface string   `json:"interface"`
		Provider  string   `json:"provider"`
		Placement string   `json:"placement"`
		Callers   []string `json:"callers"`
	}
	specDelivery struct {
		Queue string `json:"queue"`
		Unit  string `json:"unit"`
		Batch int    `json:"batch"`
		By    string `json:"by"`
	}
	specSecret struct {
		Name    string   `json:"name"`
		From    string   `json:"from"`
		ID      string   `json:"id,omitempty"`
		Readers []string `json:"readers"`
	}
)

func specOf(name string, r resolve.Resolved) spec {
	return spec{
		Definition: named{name},
		Target:     specTarget{r.Target, string(r.Kind)},
		Units: each(r.Units, func(u resolve.Unit) specUnit {
			return specUnit{
				Name: u.Name, Kind: string(u.Kind), Seam: u.Seam, Placement: u.Placement, CodeSet: u.CodeSet, Role: u.Role,
				Settings: each(u.Settings, settingOf),
				Grants:   each(u.Grants, func(g resolve.Grant) specGrant { return specGrant{g.Resource, string(g.Access)} }),
			}
		}),
		Resources: each(r.Resources, func(x resolve.UnitResource) specResource {
			return specResource{x.Name, string(x.Type), x.Variant, string(x.Composition), x.Properties}
		}),
		Seams: each(r.Seams, func(s resolve.UnitSeam) specSeam {
			return specSeam{s.Interface, s.Provider, s.Placement, each(s.Callers, itself)}
		}),
		Deliveries: each(r.Deliveries, func(d resolve.Delivery) specDelivery { return specDelivery{d.Queue, d.Unit, d.Batch, d.By} }),
		Secrets: each(r.Secrets, func(s resolve.UnitSecret) specSecret {
			return specSecret{s.Name, s.From, s.ID, each(s.Readers, itself)}
		}),
	}
}

func settingOf(s resolve.Setting) specSetting {
	from := specFrom{Output: s.From.Output, Secret: s.From.Secret, Caller: s.From.Caller}
	if len(s.From.Peers) > 0 {
		from.Peers = map[string]specPeer{}
		for wagon, p := range s.From.Peers {
			from.Peers[wagon] = specPeer{p.Mode, p.Address}
		}
	}
	out := specSetting{Name: s.Name, Secret: s.Secret, From: from}
	if value, ok := s.Shown(); ok {
		if s.From.Literal != nil {
			out.From.Literal = &value
		} else {
			out.Value = &value
		}
	}
	return out
}

// each returns what a function makes of each item. An empty list is printed as one and not as
// null.
func each[T, U any](items []T, of func(T) U) []U {
	out := make([]U, len(items))
	for i, item := range items {
		out[i] = of(item)
	}
	return out
}

func itself(s string) string { return s }

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/fate"
	"github.com/paulxiep/caravan/internal/resolve"
)

const defaultConfig = "caravan.yaml"

// options are the flags that the commands about a definition share.
type options struct {
	config string
	target string // empty when none is named
	json   bool
}

// parseOptions reads the command line of a command that takes --config, --target and, with
// withJSON, --json. Every error is an invalid invocation, found before a file is opened.
func parseOptions(name string, args []string, withJSON bool) (options, error) {
	o := options{config: defaultConfig}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	text := func(into *string, what string) func(string) error {
		return func(s string) error {
			switch {
			case s == "":
				return errors.New("it names no " + what)
			case !utf8.ValidString(s):
				return errors.New("it is not UTF-8")
			}
			*into = s
			return nil
		}
	}
	flags.Func("config", "", text(&o.config, "file"))
	flags.Func("target", "", text(&o.target, "target"))
	if withJSON {
		flags.BoolVar(&o.json, "json", false, "")
	}
	if err := flags.Parse(args); err != nil {
		return o, err
	}
	if flags.NArg() > 0 {
		return o, fmt.Errorf("unexpected argument %q; the definition is named with --config", flags.Arg(0))
	}
	return o, nil
}

// examined is what a command knows of a definition after all was asked. definition is nil
// when it could not be loaded, and then result is empty.
type examined struct {
	definition *definition.Definition
	result     resolve.Result
	found      caravan.Diagnostics
}

// examine reads the project of a definition and judges it on the selected targets. Every
// command that looks at a definition goes through here, so that what one accepts another
// does not judge otherwise. What is wrong, a file that cannot be read included, is a
// diagnostic. The error is for a fault that is not about the project.
func examine(ctx context.Context, config string, selected resolve.Selection) (examined, error) {
	text, problem := readFile(config)
	if problem != "" {
		d := diag.New(diag.CLIFileUnreadable, "the definition "+strconv.Quote(config)+" "+problem)
		d.Hint = "run the command in the directory of " + defaultConfig + ", or name the file with --config"
		return examined{found: caravan.Diagnostics{d}}, nil
	}
	d, found := caravan.LoadDefinition(caravan.Document{Name: config, Bytes: text})
	if d == nil {
		return examined{found: found}, nil
	}
	dir := directoryOf(config)
	compose, unreadable := composeOf(d, dir)
	if unreadable != nil {
		return examined{definition: d, found: append(found, *unreadable)}, nil
	}
	in := resolve.Inputs{Compose: compose, Source: os.DirFS(dir + ".")}
	result, err := resolve.Definition(ctx, d, in, selected, fate.KeyHint())
	if err != nil {
		return examined{}, err
	}
	return examined{definition: d, result: result, found: append(found, result.Diagnostics...)}, nil
}

// directoryOf returns what stands before the last part of a path, with the separator at its end:
// nothing for a name alone. It is not shortened. Where link is a symbolic link, link/.. is the
// directory above the one it leads to, and not the one that link stands in, so a shortened path
// can name another directory than the one that the definition was read from.
func directoryOf(name string) string {
	dir, _ := filepath.Split(name)
	return dir
}

// inDirectory names a file by its slash path from a directory that directoryOf returned.
// Keep ".." for the reason above, and a final "/" or "/." because it requires a directory.
func inDirectory(dir, file string) string {
	name := dir + filepath.FromSlash(file)
	if strings.HasSuffix(file, "/") || strings.HasSuffix(file, "/.") ||
		slices.Contains(strings.Split(filepath.ToSlash(name), "/"), "..") {
		return name
	}
	return filepath.Clean(name)
}

// composeNames are where a compose file is looked for when the definition names none, in this
// order, beside the definition.
var composeNames = []string{
	"infra/docker-compose.yaml", "infra/docker-compose.yml",
	"docker-compose.yaml", "docker-compose.yml",
	"compose.yaml", "compose.yml",
}

// composeOf reads the compose file of a definition that stands in dir, which
// directoryOf returned. There is none when the definition names none and none is found.
func composeOf(d *definition.Definition, dir string) (*resolve.ComposeFile, *caravan.Diagnostic) {
	if d.Compose != nil {
		name := inDirectory(dir, *d.Compose)
		// A text that also stands below a secret is not repeated, in the name of the file either.
		shown, called := display.Written(d.Positions.Own).Value("/compose", *d.Compose).Shown(), "the compose file"
		if shown {
			called += " " + strconv.Quote(name)
		}
		text, problem := readFile(name)
		if problem != "" {
			at, _ := d.Positions.At("/compose")
			found := diag.New(diag.CLIFileUnreadable, called+" "+problem)
			found.File, found.Line, found.Column, found.Pointer = at.File, at.Line, at.Column, "/compose"
			found.Hint = `"compose" is the path of the compose file from the directory of the definition`
			return nil, &found
		}
		if !shown {
			name = "compose file"
		}
		return &resolve.ComposeFile{Name: name, Data: text}, nil
	}
	for _, beside := range composeNames {
		name := inDirectory(dir, beside)
		if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) || isBelowFile(err) {
			continue
		}
		text, problem := readFile(name)
		if problem != "" {
			found := diag.New(diag.CLIFileUnreadable, "the compose file "+strconv.Quote(name)+" "+problem)
			found.Hint = `a compose file is looked for under this name; the key "compose" of the definition names another one`
			return nil, &found
		}
		return &resolve.ComposeFile{Name: name, Data: text}, nil
	}
	return nil, nil
}

// isBelowFile says that a path leads through a file, as infra/compose.yaml does where infra is
// one. There is nothing at it.
func isBelowFile(err error) bool {
	var at *fs.PathError
	if !errors.As(err, &at) {
		return false
	}
	info, statErr := os.Stat(strings.TrimSuffix(directoryOf(at.Path), string(filepath.Separator)))
	return statErr == nil && !info.IsDir()
}

// mostRead is more than a definition or a compose file may have, so that what is cut here is
// refused by its reader, which says so.
const mostRead = 8 << 20

// readFile reads a file, and says what is wrong when it cannot, to follow its name.
func readFile(name string) (text []byte, problem string) {
	info, err := os.Stat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, "is not there"
	case err == nil && info.IsDir():
		return nil, "is a directory"
	case err == nil && info.Mode()&os.ModeNamedPipe != 0:
		return nil, "is a named pipe" // opening it would wait for a writer, perhaps for ever
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, "cannot be read"
	}
	defer f.Close()
	text, err = io.ReadAll(io.LimitReader(f, mostRead))
	if err != nil {
		return nil, "cannot be read"
	}
	return text, ""
}

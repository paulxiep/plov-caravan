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
	"strings"
	"text/tabwriter"
	"unicode/utf8"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/wagons"
)

const wagonsUsage = `Usage: caravan wagons [--json] [--exclude <dir>]... [dir...]

Lists the wagons that the Python, Rust, TypeScript, JavaScript, Go and Java source
below each directory declares, the current directory when none is given. It
only reads files and needs no caravan.yaml.

  --json            print one JSON record per directory, the format of wire/wagons.md
  --exclude <dir>   leave out a directory and everything below it; repeatable
  -h, --help        this help

Nothing is left out unless you exclude it. Usual exclusions:

  Python   caravan wagons --exclude .venv .
  Rust     caravan wagons --exclude target .
  Node     caravan wagons --exclude node_modules --exclude dist .
  Go       caravan wagons --exclude vendor .
  Java     caravan wagons --exclude target .   (Gradle: --exclude build)

Every .ts, .js, .mjs, .go and .java file (.d.ts, *_test.go, _*.go and .*.go excepted)
is opened, whatever it is. A file over 4194304 bytes is not read and is an
error, so a large file in a dependency or build directory makes the list incomplete:
exclude them, as above.

Directories and exclusions are relative to the current directory. Options go
before the directories; write ./-x for a directory named -x. A directory
that is a symbolic link, or is reached through one, is refused.

Exit status: 0 when every directory was listed, 1 when one has an error or
could not be opened, 2 when the command line is invalid.
`

// wagonsRoot is one directory to scan.
type wagonsRoot struct {
	dir     string   // as given
	exclude []string // the exclusions that apply in it, relative to it
}

// runWagons implements `caravan wagons`: one call of caravan.ListWagons per
// directory.
func runWagons(args []string, stdout, stderr io.Writer) int {
	roots, asJSON, err := parseWagons(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, wagonsUsage)
		return 0
	}
	if errors.Is(err, errNoWorkingDir) {
		fmt.Fprintf(stderr, "caravan wagons: %v\n", err)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "caravan wagons: %v\n\n%s", err, wagonsUsage)
		return 2
	}
	code := 0
	for _, root := range roots {
		list, err := scanWagons(root)
		if err == nil && asJSON {
			err = writeRecord(stdout, list)
		} else if err == nil {
			err = writeListing(stdout, stderr, list)
		}
		if err != nil {
			fmt.Fprintf(stderr, "caravan wagons: %v\n", err)
			return 1
		}
		if list.Diagnostics.HasErrors() {
			code = 1
		}
	}
	return code
}

// parseWagons reads the command line. Every error is an invalid invocation,
// found before anything is scanned, except errNoWorkingDir.
func parseWagons(args []string) (roots []wagonsRoot, asJSON bool, err error) {
	var exclude []string
	flags := flag.NewFlagSet("wagons", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&asJSON, "json", false, "")
	flags.Func("exclude", "", func(dir string) error {
		switch {
		case dir == "":
			return errors.New("it names no directory")
		case dir[0] == '-':
			// More likely a forgotten directory than one of that name.
			return fmt.Errorf("it starts with a dash; write ./%s for a directory of that name", dir)
		}
		exclude = append(exclude, dir)
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return nil, false, err
	}
	dirs := flags.Args()
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	// No option's value can be "--", so one just before the directories is
	// the end of the options.
	literal := flags.NArg() < len(args) && args[len(args)-flags.NArg()-1] == "--"
	var wd workingDir
	if len(exclude) > 0 {
		if wd, err = findWorkingDir(); err != nil {
			return nil, false, err
		}
	}
	for _, dir := range dirs {
		switch {
		case dir == "":
			return nil, false, errors.New("a directory argument is empty")
		case !utf8.ValidString(dir):
			return nil, false, fmt.Errorf("the directory %+q is not UTF-8, so its record cannot be written", dir)
		case dir[0] == '-' && !literal:
			return nil, false, fmt.Errorf("the argument %s starts with a dash; options go before the directories, and a directory of that name is written ./%s", dir, dir)
		}
		applies, err := exclusionsWithin(wd, dir, exclude)
		if err != nil {
			return nil, false, err
		}
		roots = append(roots, wagonsRoot{dir, applies})
	}
	return roots, asJSON, nil
}

// errNoWorkingDir is a working directory that cannot be found, so that
// exclusions cannot be compared with the directories.
var errNoWorkingDir = errors.New("the current directory cannot be found")

// workingDir is the current directory under its two names: its real path, by
// which the system reads "..", and the path the shell reached it by, which
// differs when that passes through a link.
type workingDir struct{ real, shell string }

func findWorkingDir() (workingDir, error) {
	shell, err := os.Getwd()
	if err != nil {
		return workingDir{}, fmt.Errorf("%w: %w", errNoWorkingDir, err)
	}
	real, err := filepath.EvalSymlinks(shell)
	if err != nil {
		return workingDir{}, fmt.Errorf("%w: %w", errNoWorkingDir, err)
	}
	return workingDir{real, shell}, nil
}

// abs returns p as an absolute, cleaned path from the real current directory.
// A path that leads through the shell's name for that directory is given its
// real name instead; no other link is resolved.
func (wd workingDir) abs(p string) string {
	if !filepath.IsAbs(p) {
		return filepath.Join(wd.real, p)
	}
	if rel, below := relative(wd.shell, p); below {
		return filepath.Join(wd.real, rel)
	}
	return filepath.Clean(p)
}

// exclusionsWithin returns the exclusions that apply in dir, relative to it
// and slash-separated: "." for one that is dir or above it. Paths are
// compared as cleaned text.
func exclusionsWithin(wd workingDir, dir string, exclude []string) ([]string, error) {
	var applies []string
	for _, e := range exclude {
		rel, ok := applied(wd.abs(dir), wd.abs(e))
		if !ok {
			continue
		}
		if strings.ContainsAny(rel, "\\:\x00") || !utf8.ValidString(rel) {
			return nil, fmt.Errorf("--exclude %+q cannot be written in the record: it holds a backslash or a colon, or is not UTF-8", e)
		}
		applies = append(applies, rel)
	}
	return applies, nil
}

// applied returns what an exclusion leaves out of a directory, relative to it,
// and whether it leaves out anything. Both are absolute.
func applied(dir, exclusion string) (string, bool) {
	if rel, below := relative(dir, exclusion); below {
		return rel, true
	}
	_, above := relative(exclusion, dir)
	return ".", above
}

// relative returns to relative to from, slash-separated, and whether it is
// from or below it.
func relative(from, to string) (string, bool) {
	rel, err := filepath.Rel(from, to)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	return rel, rel != ".." && !strings.HasPrefix(rel, "../")
}

// scanWagons lists one directory. The library scans it as the root of a file
// system of its own, so the path that leads to it is checked here.
func scanWagons(root wagonsRoot) (*wagons.List, error) {
	if !slices.Contains(root.exclude, ".") {
		if d := checkStart(root.dir); d != nil {
			return &wagons.List{Root: root.dir, Excluded: excludedList(root.exclude), Diagnostics: caravan.Diagnostics{*d}}, nil
		}
	}
	list, _, err := caravan.ListWagons(context.Background(), os.DirFS(root.dir), wagons.Options{Exclude: root.exclude})
	if err != nil {
		return nil, err
	}
	list.Root = root.dir
	return list, nil
}

// excludedList is the record's form of the exclusions: sorted, without
// duplicates.
func excludedList(exclude []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(exclude)))
}

// checkStart examines each component of dir as given, before any ".." is
// collapsed, and returns the finding for the first that is a link, is missing,
// is not a directory or cannot be read. The messages are those the library
// gives for Options.Dir.
func checkStart(dir string) *caravan.Diagnostic {
	refuse := func(hint, format string, at string) *caravan.Diagnostic {
		return &caravan.Diagnostic{Severity: caravan.SeverityError, Code: "wagons.root-unreadable", Message: fmt.Sprintf(format, at), Hint: hint}
	}
	for _, at := range prefixes(dir) {
		info, err := os.Lstat(at)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return refuse("", `there is no directory "%s"`, at)
		case err != nil:
			return refuse("", `the directory "%s" cannot be read`, at)
		case info.Mode()&fs.ModeSymlink != 0:
			return refuse("name the real directory", `the directory "%s" is a symbolic link`, at)
		case !info.IsDir():
			return refuse("", `"%s" is not a directory`, at)
		}
	}
	f, err := os.Open(dir)
	if err != nil {
		return refuse("", `the directory "%s" cannot be read`, dir)
	}
	f.Close()
	return nil
}

// prefixes returns dir up to the end of each of its components, in order,
// each without a separator after it: "./a//b/" gives ".", "./a", "./a//b".
// The root of an absolute path is not a component.
func prefixes(dir string) []string {
	var out []string
	start := len(filepath.VolumeName(dir))
	for i := start; i <= len(dir); i++ {
		if i > start && (i == len(dir) || os.IsPathSeparator(dir[i])) && !os.IsPathSeparator(dir[i-1]) {
			out = append(out, dir[:i])
		}
	}
	return out
}

func writeRecord(w io.Writer, list *wagons.List) error {
	record, err := wagons.Encode(list)
	if err != nil {
		return err
	}
	_, err = w.Write(record)
	return err
}

// writeListing writes the form for people: the rows to stdout, the findings to
// stderr. A list with an error says it is incomplete. A file is named from the
// current directory, so it can be opened from there.
func writeListing(stdout, stderr io.Writer, list *wagons.List) error {
	table := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	incomplete := ""
	if list.Diagnostics.HasErrors() {
		incomplete = ", incomplete"
	}
	switch n := len(list.Wagons); n {
	case 0:
		fmt.Fprintf(table, "%s: no wagons%s\n", list.Root, incomplete)
	case 1:
		fmt.Fprintf(table, "%s: 1 wagon%s\n", list.Root, incomplete)
	default:
		fmt.Fprintf(table, "%s: %d wagons%s\n", list.Root, n, incomplete)
	}
	for _, w := range list.Wagons {
		described := "no description"
		if d := w.Description; d != nil {
			described = d.Version + " " + filepath.Join(list.Root, d.Path)
		}
		fmt.Fprintf(table, "  %s\t%s\t%s:%d\t%s\n", w.Interface, w.Language, filepath.Join(list.Root, w.File), w.Line, described)
	}
	if err := table.Flush(); err != nil {
		return err
	}
	for _, d := range list.Diagnostics {
		if d.File != "" {
			d.File = filepath.Join(list.Root, d.File)
		}
		if _, err := fmt.Fprintln(stderr, d.Text()); err != nil {
			return err
		}
	}
	return nil
}

// Command generate writes the list of the time zones that a definition may name: every name of the IANA database
// that a Go toolchain carries, links included, one a line and in the order of their bytes. It leaves out Factory,
// which stands for a machine whose zone was never set.
//
// Usage: generate <GOROOT>
//
// It reads three files of the toolchain: VERSION, lib/time/zoneinfo.zip, and lib/time/update.bash, which names the
// release the archive was made from. It prints the list, and nothing when one of them is not as expected.
package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: generate <GOROOT>")
		os.Exit(2)
	}
	list, err := generate(os.Args[1])
	if err == nil {
		_, err = os.Stdout.Write(list)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		os.Exit(1)
	}
}

var release = regexp.MustCompile(`(?m)^DATA=([0-9]{4}[a-z]+)\r?$`)

// generate returns the list for the toolchain at root.
func generate(root string) ([]byte, error) {
	version, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		return nil, err
	}
	goVersion, _, _ := strings.Cut(string(version), "\n")
	script, err := os.ReadFile(filepath.Join(root, "lib", "time", "update.bash"))
	if err != nil {
		return nil, err
	}
	found := release.FindAllSubmatch(script, -1)
	if len(found) != 1 {
		return nil, errors.New("lib/time/update.bash does not name one release")
	}
	names, err := zones(filepath.Join(root, "lib", "time", "zoneinfo.zip"))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "# The time zones of the IANA database, release %s, as %s carries it.\n", found[0][1], strings.TrimSpace(goVersion))
	out.WriteString("# Written by tools/verify/zone-list.sh, which also checks it. Do not edit.\n")
	for _, name := range names {
		out.WriteString(name + "\n")
	}
	return out.Bytes(), nil
}

// zones returns the names in the archive, in order.
func zones(archive string) ([]string, error) {
	r, err := zip.OpenReader(archive)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var names []string
	for _, f := range r.File {
		if !strings.HasSuffix(f.Name, "/") && f.Name != "Factory" {
			names = append(names, f.Name)
		}
	}
	if len(names) == 0 {
		return nil, errors.New("lib/time/zoneinfo.zip holds no zone")
	}
	slices.Sort(names)
	return names, nil
}

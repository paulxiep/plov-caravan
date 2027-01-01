package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestUnavailableCommands: compile, up and down say that they are not there, whatever follows
// them and wherever they run. No file is opened for that: a directory in the place of the
// definition, or no working directory at all, changes nothing.
func TestUnavailableCommands(t *testing.T) {
	empty, odd := t.TempDir(), t.TempDir()
	for _, name := range []string{"caravan.yaml", "compose.yaml", "infra"} {
		if err := os.Mkdir(filepath.Join(odd, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		dir, name string
		args      []string
	}{
		{empty, "compile", nil},
		{empty, "up", []string{"--target=dev", "--help"}},
		{empty, "down", []string{"--no-such-flag", "stray", ""}},
		{odd, "compile", []string{"--config", "caravan.yaml", "--target", "dev"}},
		{odd, "up", nil},
		{odd, "down", []string{"--target="}},
	} {
		want := result{code: 1, stderr: `error: "caravan ` + c.name + `" is not available in this build [cli.command-unavailable]` + "\n" +
			`  hint: "caravan validate" checks a definition, and "caravan spec" shows what one target gets` + "\n"}
		if got := runIn(t, c.dir, append([]string{c.name}, c.args...)...); got != want {
			t.Errorf("%s %q: got %+v\nwant %+v", c.name, c.args, got, want)
		}
	}
	for _, dir := range []string{empty, odd} {
		entries, err := os.ReadDir(dir)
		if want := map[string]int{empty: 0, odd: 3}[dir]; err != nil || len(entries) != want {
			t.Errorf("%s holds %d entries, want %d: %v", dir, len(entries), want, err)
		}
	}
}

func TestUnavailableWithoutWorkingDirectory(t *testing.T) {
	onLinux(t)
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", `rmdir "$PWD" && exec "$0" compile --config caravan.yaml`, os.Args[0])
	cmd.Dir = gone
	cmd.Env = append(os.Environ(), "CARAVAN_TEST_RUN_MAIN=1")
	out, _ := cmd.CombinedOutput()
	const want = `error: "caravan compile" is not available in this build [cli.command-unavailable]` + "\n" +
		`  hint: "caravan validate" checks a definition, and "caravan spec" shows what one target gets` + "\n"
	if code := cmd.ProcessState.ExitCode(); code != 1 || string(out) != want {
		t.Errorf("exit %d: %s", code, out)
	}
}

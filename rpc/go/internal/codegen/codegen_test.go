package codegen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/conformance/wire/description"
)

func TestPascalCase(t *testing.T) {
	cases := map[string]string{
		"customer_id": "CustomerId",
		"user_i_d":    "UserID",
		"userid":      "Userid",
		"ping":        "Ping",
		"echo_bytes":  "EchoBytes",
	}
	for in, want := range cases {
		if got := PascalCase(in); got != want {
			t.Errorf("PascalCase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOutputFileName(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"billing.interface.json", "billing.caravan.go"},
		{"conformance-1.2.0.interface.json", "conformance-1.2.0.caravan.go"},
		{"billing_windows.interface.json", "caravan.billing__windows.caravan.go"},
		{"billing_linux.interface.json", "caravan.billing__linux.caravan.go"},
		{"billing_amd64.interface.json", "caravan.billing__amd64.caravan.go"},
		{"billing_test.interface.json", "caravan.billing__test.caravan.go"},
		{"_hidden.interface.json", "caravan.__hidden.caravan.go"},
		{".dot.interface.json", "caravan._x2edot.caravan.go"},
		{"con.interface.json", "caravan.con.caravan.go"},
		{"CON.v1.interface.json", "caravan.CON_x2ev1.caravan.go"},
		{"nul.interface.json", "caravan.nul.caravan.go"},
		{"com1.interface.json", "caravan.com1.caravan.go"},
		{"lpt9.interface.json", "caravan.lpt9.caravan.go"},
		{"caravan.interface.json", "caravan.caravan.caravan.go"},
		{"Caravan.v2.interface.json", "caravan.Caravan_x2ev2.caravan.go"},
		{"a..b.interface.json", "caravan.a_x2e_x2eb.caravan.go"},
		{"caf\u00e9.interface.json", "caravan.caf_xc3_xa9.caravan.go"},
	}
	for _, tc := range valid {
		got, err := OutputFileName(tc.in)
		if err != nil {
			t.Errorf("OutputFileName(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("OutputFileName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"billing.json",
		".interface.json",
		"..interface.json",
		"...interface.json",
		"a/b.interface.json",
		"a\\b.interface.json",
		"a:b.interface.json",
		"a\x00b.interface.json",
		"a\x1fb.interface.json",
		"a\x7fb.interface.json",
		string([]byte{0xff}) + ".interface.json",
		strings.Repeat("a", 250) + ".interface.json",
	}
	for _, in := range invalid {
		if got, err := OutputFileName(in); err == nil {
			t.Errorf("OutputFileName(%q) = %q, want error", in, got)
		}
	}
}

func TestPlatformSensitiveStemsZeroIgnoredGoFiles(t *testing.T) {
	minimalPath := filepath.Join("..", "..", "..", "..", "conformance", "wire", "testdata", "canonical", "accept", "minimal.interface.json")
	minimalBytes, err := os.ReadFile(minimalPath)
	if err != nil {
		t.Fatalf("read minimal.interface.json: %v", err)
	}

	stems := []string{
		"billing_windows",
		"billing_linux",
		"billing_darwin",
		"billing_amd64",
		"billing_arm64",
		"billing_test",
		"_leading",
		".dotfile",
		"con",
		"nul.v1",
		"caravan",
		"a..b",
	}
	if len(stems) != 12 {
		t.Fatalf("expected 12 platform-sensitive stems, got %d", len(stems))
	}

	// Verify each stem individually in its own package across linux/amd64, windows/amd64, linux/arm64.
	platforms := [][2]string{
		{"linux", "amd64"},
		{"windows", "amd64"},
		{"linux", "arm64"},
	}
	rpcGoAbs, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs rpc/go: %v", err)
	}
	wireAbs, err := filepath.Abs(filepath.Join("..", "..", "..", "..", "conformance", "wire"))
	if err != nil {
		t.Fatalf("abs wire: %v", err)
	}

	tmpMod := t.TempDir()
	goMod := fmt.Sprintf(
		"module example.com/stemcheck\n\ngo 1.26\n\nrequire (\n\tgithub.com/paulxiep/caravan/conformance/wire v0.0.0\n\tgithub.com/paulxiep/caravan/rpc/go v0.0.0\n)\n\nreplace (\n\tgithub.com/paulxiep/caravan/conformance/wire => %s\n\tgithub.com/paulxiep/caravan/rpc/go => %s\n)\n",
		filepath.ToSlash(wireAbs), filepath.ToSlash(rpcGoAbs),
	)
	if err := os.WriteFile(filepath.Join(tmpMod, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}

	for i, stem := range stems {
		pkgDir := filepath.Join(tmpMod, fmt.Sprintf("p%02d", i))
		if err := os.MkdirAll(pkgDir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		inFile := filepath.Join(pkgDir, stem+".interface.json")
		if err := os.WriteFile(inFile, minimalBytes, 0o644); err != nil {
			t.Fatalf("write %s: %v", inFile, err)
		}
		if err := Run(RunOptions{Package: fmt.Sprintf("p%02d", i), Inputs: []string{inFile}}); err != nil {
			t.Fatalf("Run(%s): %v", stem, err)
		}
	}

	for _, plat := range platforms {
		cmd := exec.Command("go", "list", "-json", "./...")
		cmd.Dir = tmpMod
		cmd.Env = append(os.Environ(), "GOOS="+plat[0], "GOARCH="+plat[1], "GOPROXY=off")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list (%s/%s) failed: %v\n%s", plat[0], plat[1], err, string(out))
		}
		dec := json.NewDecoder(bytes.NewReader(out))
		pkgCount := 0
		for dec.More() {
			var info struct {
				ImportPath     string
				GoFiles        []string
				IgnoredGoFiles []string
			}
			if err := dec.Decode(&info); err != nil {
				t.Fatalf("decode go list: %v", err)
			}
			pkgCount++
			if len(info.IgnoredGoFiles) != 0 {
				t.Errorf("%s/%s package %s has IgnoredGoFiles=%v", plat[0], plat[1], info.ImportPath, info.IgnoredGoFiles)
			}
			if len(info.GoFiles) != 1 {
				t.Errorf("%s/%s package %s has GoFiles=%v, want 1", plat[0], plat[1], info.ImportPath, info.GoFiles)
			}
		}
		if pkgCount != len(stems) {
			t.Fatalf("%s/%s listed %d packages, want %d", plat[0], plat[1], pkgCount, len(stems))
		}
	}

	// Negative control: unprefixed _leading.caravan.go is ignored by go/build, and
	// billing_windows.go is ignored on linux/amd64.
	negDir := filepath.Join(tmpMod, "negctrl")
	if err := os.MkdirAll(negDir, 0o755); err != nil {
		t.Fatalf("mkdir negctrl: %v", err)
	}
	if err := os.WriteFile(filepath.Join(negDir, "keep.go"), []byte("package negctrl\n"), 0o644); err != nil {
		t.Fatalf("write keep.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(negDir, "billing_windows.go"), []byte("package negctrl\n"), 0o644); err != nil {
		t.Fatalf("write billing_windows.go: %v", err)
	}
	cmd := exec.Command("go", "list", "-json", "./negctrl")
	cmd.Dir = tmpMod
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list negctrl: %v\n%s", err, string(out))
	}
	var negInfo struct {
		IgnoredGoFiles []string
	}
	if err := json.Unmarshal(out, &negInfo); err != nil {
		t.Fatalf("unmarshal negctrl: %v", err)
	}
	if len(negInfo.IgnoredGoFiles) != 1 || negInfo.IgnoredGoFiles[0] != "billing_windows.go" {
		t.Fatalf("negative control IgnoredGoFiles = %v, want [billing_windows.go]", negInfo.IgnoredGoFiles)
	}
}

func TestAllAcceptedCorpusGenerateCompileVetAndIdempotency(t *testing.T) {
	repoRoot := filepath.Join("..", "..", "..", "..")
	corpusDirs := []string{
		filepath.Join(repoRoot, "testdata", "interface", "schema", "accept"),
		filepath.Join(repoRoot, "testdata", "interface", "semantic"),
		filepath.Join(repoRoot, "conformance", "testdata", "descriptions"),
		filepath.Join(repoRoot, "conformance", "wire", "testdata", "canonical", "accept"),
	}

	var files []string
	for _, dir := range corpusDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir %s: %v", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), InterfaceSuffix) {
				continue
			}
			full := filepath.Join(dir, e.Name())
			raw, err := os.ReadFile(full)
			if err != nil {
				t.Fatalf("read %s: %v", full, err)
			}
			// Only include files accepted by description.Read (semantic dir may contain reject subdirs, already skipped).
			if _, err := description.Read(raw); err != nil {
				continue
			}
			files = append(files, full)
		}
	}
	sort.Strings(files)
	if len(files) != 47 {
		t.Fatalf("found %d accepted .interface.json files, want 47", len(files))
	}

	rpcGoAbs, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs rpc/go: %v", err)
	}
	wireAbs, err := filepath.Abs(filepath.Join(repoRoot, "conformance", "wire"))
	if err != nil {
		t.Fatalf("abs wire: %v", err)
	}
	tmpMod := t.TempDir()
	goMod := fmt.Sprintf(
		"module example.com/corpuscheck\n\ngo 1.26\n\nrequire (\n\tgithub.com/paulxiep/caravan/conformance/wire v0.0.0\n\tgithub.com/paulxiep/caravan/rpc/go v0.0.0\n)\n\nreplace (\n\tgithub.com/paulxiep/caravan/conformance/wire => %s\n\tgithub.com/paulxiep/caravan/rpc/go => %s\n)\n",
		filepath.ToSlash(wireAbs), filepath.ToSlash(rpcGoAbs),
	)
	if err := os.WriteFile(filepath.Join(tmpMod, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}

	for idx, srcPath := range files {
		raw, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatalf("read %s: %v", srcPath, err)
		}
		desc, err := description.Read(raw)
		if err != nil {
			t.Fatalf("description.Read(%s): %v", srcPath, err)
		}
		base := filepath.Base(srcPath)

		for _, callerMode := range []bool{false, true} {
			modeTag := "prov"
			if callerMode {
				modeTag = "call"
			}
			pkgName := fmt.Sprintf("c%02d_%s", idx, modeTag)
			pkgDir := filepath.Join(tmpMod, pkgName)
			if err := os.MkdirAll(pkgDir, 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			dstIn := filepath.Join(pkgDir, base)
			if err := os.WriteFile(dstIn, raw, 0o644); err != nil {
				t.Fatalf("write input: %v", err)
			}

			opts := RunOptions{Caller: callerMode, Package: pkgName, Inputs: []string{dstIn}}
			if err := Run(opts); err != nil {
				t.Fatalf("Run(%s, caller=%v): %v", srcPath, callerMode, err)
			}

			outBase, err := OutputFileName(base)
			if err != nil {
				t.Fatalf("OutputFileName(%s): %v", base, err)
			}
			outPath := filepath.Join(pkgDir, outBase)
			firstBytes, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatalf("read generated %s: %v", outPath, err)
			}

			// Verify context import omitted when len(desc.Methods) == 0.
			if len(desc.Methods) == 0 && bytes.Contains(firstBytes, []byte(`"context"`)) {
				t.Errorf("%s (caller=%v): emitted unused context import for 0-method interface", srcPath, callerMode)
			}

			// Verify head parser recognizes our generated file.
			head := ParseGoHead(firstBytes)
			wantKind := HeadWagon
			if callerMode {
				wantKind = HeadCaller
			}
			if head.Kind != wantKind || head.Form != "go" || head.File != base || head.Interface != desc.Name || head.Version != desc.Version.String() || head.Digest != desc.Digest {
				t.Errorf("%s (caller=%v): ParseGoHead = %+v, want kind=%s file=%q iface=%q ver=%q digest=%q",
					srcPath, callerMode, head, wantKind, base, desc.Name, desc.Version.String(), desc.Digest)
			}

			// Verify --check passes.
			if err := Run(RunOptions{Caller: callerMode, Package: pkgName, Check: true, Inputs: []string{dstIn}}); err != nil {
				t.Errorf("--check(%s, caller=%v): %v", srcPath, callerMode, err)
			}

			// Verify byte-identical regeneration.
			if err := Run(opts); err != nil {
				t.Fatalf("second Run(%s, caller=%v): %v", srcPath, callerMode, err)
			}
			secondBytes, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatalf("read regenerated %s: %v", outPath, err)
			}
			if !bytes.Equal(firstBytes, secondBytes) {
				t.Errorf("%s (caller=%v): regeneration not byte-identical", srcPath, callerMode)
			}
		}
	}

	// Compile and vet all 94 generated packages in one go build + go vet call.
	buildCmd := exec.Command("go", "build", "./...")
	buildCmd.Dir = tmpMod
	buildCmd.Env = append(os.Environ(), "GOPROXY=off")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build across all 47 corpus files failed: %v\n%s", err, string(out))
	}

	vetCmd := exec.Command("go", "vet", "./...")
	vetCmd.Dir = tmpMod
	vetCmd.Env = append(os.Environ(), "GOPROXY=off")
	if out, err := vetCmd.CombinedOutput(); err != nil {
		t.Fatalf("go vet across all 47 corpus files failed: %v\n%s", err, string(out))
	}
}

func TestOverwriteRefusalAndCheckReadOnly(t *testing.T) {
	minimalPath := filepath.Join("..", "..", "..", "..", "conformance", "wire", "testdata", "canonical", "accept", "minimal.interface.json")
	minimalBytes, err := os.ReadFile(minimalPath)
	if err != nil {
		t.Fatalf("read minimal.interface.json: %v", err)
	}

	snapshotDir := func(t *testing.T, dir string) map[string][]byte {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir: %v", err)
		}
		m := make(map[string][]byte, len(entries))
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			info, err := os.Lstat(p)
			if err != nil {
				t.Fatalf("lstat: %v", err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				target, _ := os.Readlink(p)
				m[e.Name()] = []byte("SYMLINK:" + target)
				continue
			}
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read %s: %v", p, err)
			}
			m[e.Name()] = b
		}
		return m
	}

	assertDirUnchanged := func(t *testing.T, before, after map[string][]byte) {
		t.Helper()
		if len(before) != len(after) {
			t.Fatalf("directory file count changed: before=%d after=%d", len(before), len(after))
		}
		for k, v := range before {
			av, ok := after[k]
			if !ok || !bytes.Equal(v, av) {
				t.Fatalf("file %q modified despite refusal", k)
			}
		}
	}

	t.Run("check-missing-is-readonly", func(t *testing.T) {
		dir := t.TempDir()
		in := filepath.Join(dir, "minimal.interface.json")
		if err := os.WriteFile(in, minimalBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotDir(t, dir)
		if err := Run(RunOptions{Package: "p", Check: true, Inputs: []string{in}}); err == nil {
			t.Fatal("expected --check error on missing output")
		}
		assertDirUnchanged(t, before, snapshotDir(t, dir))
	})

	t.Run("refuse-handwritten-overwrite", func(t *testing.T) {
		dir := t.TempDir()
		in := filepath.Join(dir, "minimal.interface.json")
		out := filepath.Join(dir, "minimal.caravan.go")
		if err := os.WriteFile(in, minimalBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(out, []byte("package p\n// hand-written\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotDir(t, dir)
		if err := Run(RunOptions{Package: "p", Inputs: []string{in}}); err == nil {
			t.Fatal("expected refusal overwriting hand-written file")
		}
		assertDirUnchanged(t, before, snapshotDir(t, dir))
	})

	t.Run("refuse-wrong-role-overwrite", func(t *testing.T) {
		dir := t.TempDir()
		in := filepath.Join(dir, "minimal.interface.json")
		if err := os.WriteFile(in, minimalBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Run(RunOptions{Package: "p", Caller: false, Inputs: []string{in}}); err != nil {
			t.Fatalf("initial generate: %v", err)
		}
		before := snapshotDir(t, dir)
		if err := Run(RunOptions{Package: "p", Caller: true, Inputs: []string{in}}); err == nil {
			t.Fatal("expected refusal overwriting provider file with --caller")
		}
		assertDirUnchanged(t, before, snapshotDir(t, dir))
	})

	t.Run("refuse-symlink-output", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks require elevated privileges on Windows")
		}
		dir := t.TempDir()
		in := filepath.Join(dir, "minimal.interface.json")
		if err := os.WriteFile(in, minimalBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, "target.go")
		if err := os.WriteFile(target, []byte("package p\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "minimal.caravan.go")); err != nil {
			t.Fatal(err)
		}
		before := snapshotDir(t, dir)
		if err := Run(RunOptions{Package: "p", Inputs: []string{in}}); err == nil {
			t.Fatal("expected refusal overwriting symlink")
		}
		assertDirUnchanged(t, before, snapshotDir(t, dir))
	})

	t.Run("refuse-case-aliased-collision-atomically", func(t *testing.T) {
		dir := t.TempDir()
		in1 := filepath.Join(dir, "Foo.interface.json")
		in2 := filepath.Join(dir, "foo.interface.json")
		if err := os.WriteFile(in1, minimalBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(in2, minimalBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotDir(t, dir)
		if err := Run(RunOptions{Package: "p", Inputs: []string{in1, in2}}); err == nil {
			t.Fatal("expected collision refusal for Foo.interface.json and foo.interface.json")
		}
		assertDirUnchanged(t, before, snapshotDir(t, dir))
	})

	t.Run("refuse-relative-and-absolute-alias-atomically", func(t *testing.T) {
		dir := t.TempDir()
		inAbs := filepath.Join(dir, "audit.interface.json")
		if err := os.WriteFile(inAbs, minimalBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(dir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })
		before := snapshotDir(t, dir)
		if err := Run(RunOptions{Package: "p", Inputs: []string{"audit.interface.json", inAbs}}); err == nil {
			t.Fatal("expected collision refusal for relative and absolute paths to the same output")
		}
		assertDirUnchanged(t, before, snapshotDir(t, dir))
	})

	t.Run("refuse-cross-file-package-symbol-collision-atomically", func(t *testing.T) {
		auditJSON := []byte(`{
  "format": "build.caravanserai.interface",
  "methods": [
    {
      "name": "record",
      "params": [
        {
          "name": "event",
          "schema": {
            "type": "string"
          }
        }
      ]
    }
  ],
  "name": "Audit",
  "schemaVersion": "0.1.0",
  "version": "1.0.0"
}
`)
		ledgerJSON := bytes.ReplaceAll(auditJSON, []byte(`"Audit"`), []byte(`"Ledger"`))
		dir := t.TempDir()
		in1 := filepath.Join(dir, "audit.interface.json")
		in2 := filepath.Join(dir, "ledger.interface.json")
		if err := os.WriteFile(in1, auditJSON, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(in2, ledgerJSON, 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotDir(t, dir)
		err := Run(RunOptions{Package: "duo", Inputs: []string{in1, in2}})
		if err == nil {
			t.Fatal("expected package-level symbol collision refusal for shared RecordArgs/RecordInput")
		}
		if !strings.Contains(err.Error(), "RecordArgs") || !strings.Contains(err.Error(), "separate Go packages") {
			t.Fatalf("unexpected collision error: %v", err)
		}
		assertDirUnchanged(t, before, snapshotDir(t, dir))

		// Positive control: distinct method names in the same package succeed.
		ledgerDistinct := bytes.ReplaceAll(ledgerJSON, []byte(`"record"`), []byte(`"append"`))
		if err := os.WriteFile(in2, ledgerDistinct, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Run(RunOptions{Package: "duo", Inputs: []string{in1, in2}}); err != nil {
			t.Fatalf("expected non-overlapping batch to succeed, got: %v", err)
		}
	})

	t.Run("refuse-generated-output-over-4mib-atomically", func(t *testing.T) {
		dir := t.TempDir()
		smallIn := filepath.Join(dir, "small.interface.json")
		if err := os.WriteFile(smallIn, minimalBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		var wide bytes.Buffer
		wide.WriteString("{\n  \"format\": \"build.caravanserai.interface\",\n  \"methods\": [\n")
		for i := 0; i < 3600; i++ {
			fmt.Fprintf(&wide, "    {\n      \"name\": \"record%05d\",\n      \"params\": [\n        {\n          \"name\": \"event\",\n          \"schema\": {\n            \"type\": \"string\"\n          }\n        }\n      ]\n    }", i)
			if i < 3599 {
				wide.WriteString(",")
			}
			wide.WriteString("\n")
		}
		wide.WriteString("  ],\n  \"name\": \"Wide\",\n  \"schemaVersion\": \"0.1.0\",\n  \"version\": \"1.0.0\"\n}\n")
		wideIn := filepath.Join(dir, "wide.interface.json")
		if err := os.WriteFile(wideIn, wide.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotDir(t, dir)
		err := Run(RunOptions{Package: "wide", Inputs: []string{smallIn, wideIn}})
		if err == nil {
			t.Fatal("expected refusal for generated output exceeding 4 MiB")
		}
		if !strings.Contains(err.Error(), "wide.caravan.go") || !strings.Contains(err.Error(), "exceeding") {
			t.Fatalf("unexpected size refusal error: %v", err)
		}
		assertDirUnchanged(t, before, snapshotDir(t, dir))
	})

	t.Run("directory-symlink-followed-by-dotdot-preserves-unrelated-binding", func(t *testing.T) {
		root := t.TempDir()
		ordersDir := filepath.Join(root, "orders")
		billingDir := filepath.Join(root, "billing")
		billingV1 := filepath.Join(billingDir, "v1")
		if err := os.MkdirAll(ordersDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(billingV1, 0o755); err != nil {
			t.Fatal(err)
		}
		auditJSON := []byte("{\n  \"format\": \"build.caravanserai.interface\",\n  \"methods\": [\n    {\n      \"name\": \"record\",\n      \"params\": [\n        {\n          \"name\": \"event\",\n          \"schema\": {\n            \"type\": \"string\"\n          }\n        }\n      ]\n    }\n  ],\n  \"name\": \"Audit\",\n  \"schemaVersion\": \"0.1.0\",\n  \"version\": \"1.0.0\"\n}\n")
		ledgerJSON := bytes.ReplaceAll(auditJSON, []byte(`"Audit"`), []byte(`"Ledger"`))
		ordersIn := filepath.Join(ordersDir, "audit.interface.json")
		billingIn := filepath.Join(billingDir, "audit.interface.json")
		if err := os.WriteFile(ordersIn, auditJSON, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(billingIn, ledgerJSON, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..", "billing", "v1"), filepath.Join(ordersDir, "current")); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlinks unavailable on Windows: %v", err)
			}
			t.Fatal(err)
		}
		if err := os.Symlink(billingDir, filepath.Join(root, "aliased")); err != nil {
			t.Fatal(err)
		}

		// Plain symlink alias collision must still be refused atomically.
		if err := Run(RunOptions{Package: "api", Inputs: []string{billingIn, filepath.Join(root, "aliased", "audit.interface.json")}}); err == nil {
			t.Fatal("expected collision refusal for symlink-aliased input")
		}
		if _, err := os.Stat(filepath.Join(billingDir, "audit.caravan.go")); !os.IsNotExist(err) {
			t.Fatalf("billing/audit.caravan.go should not exist after collision refusal: %v", err)
		}

		// Generate orders/audit.caravan.go and snapshot it.
		if err := Run(RunOptions{Package: "api", Inputs: []string{ordersIn}}); err != nil {
			t.Fatalf("generate orders: %v", err)
		}
		ordersOut := filepath.Join(ordersDir, "audit.caravan.go")
		expectedOrders, err := os.ReadFile(ordersOut)
		if err != nil {
			t.Fatal(err)
		}

		// Generate through orders/current/../audit.interface.json (which resolves to billing/audit.interface.json).
		// Construct the path without filepath.Join so "current/.." is not cleaned away before Run sees it.
		sep := string(os.PathSeparator)
		symlinkedIn := ordersDir + sep + "current" + sep + ".." + sep + "audit.interface.json"
		if err := Run(RunOptions{Package: "api", Inputs: []string{symlinkedIn}}); err != nil {
			t.Fatalf("generate through symlinked parent: %v", err)
		}
		if err := Run(RunOptions{Package: "api", Check: true, Inputs: []string{symlinkedIn}}); err != nil {
			t.Fatalf("check through symlinked parent: %v", err)
		}
		gotOrders, err := os.ReadFile(ordersOut)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(expectedOrders, gotOrders) {
			t.Fatal("orders/audit.caravan.go was modified while generating billing/audit.interface.json")
		}
		billingOut, err := os.ReadFile(filepath.Join(billingDir, "audit.caravan.go"))
		if err != nil {
			t.Fatalf("expected billing/audit.caravan.go beside resolved description: %v", err)
		}
		if !bytes.Contains(billingOut, []byte("Ledger")) {
			t.Fatal("billing/audit.caravan.go missing Ledger binding")
		}
		if err := Run(RunOptions{Package: "api", Check: true, Inputs: []string{billingIn}}); err != nil {
			t.Fatalf("check billing/audit.interface.json: %v", err)
		}
		if err := Run(RunOptions{Package: "api", Check: true, Inputs: []string{ordersIn}}); err != nil {
			t.Fatalf("check orders/audit.interface.json: %v", err)
		}
	})
}

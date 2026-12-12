package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire"
	"github.com/paulxiep/caravan/conformance/wire/description"
)

const (
	wireSuitePath     = "../vectors/wire-v2.json"
	versionsSuitePath = "../vectors/versions.json"
	descriptionsDir   = "../testdata/descriptions"
)

func loadBoth(t *testing.T) (*peer.VectorSuite, []byte, *VersionSuite, []byte) {
	t.Helper()
	suiteRaw, err := os.ReadFile(wireSuitePath)
	if err != nil {
		t.Fatal(err)
	}
	suite, err := peer.ParseVectorSuite(suiteRaw)
	if err != nil {
		t.Fatal(err)
	}
	versionsRaw, err := os.ReadFile(versionsSuitePath)
	if err != nil {
		t.Fatal(err)
	}
	versions, err := ParseVersionSuite(versionsRaw)
	if err != nil {
		t.Fatalf("versions.json: %v", err)
	}
	if err := versions.checkAgainst(suite); err != nil {
		t.Fatalf("versions.json against wire-v2.json: %v", err)
	}
	return suite, suiteRaw, versions, versionsRaw
}

// TestVersionSuiteLoadsAndResolves: the published file loads strictly, every
// call set resolves into a file any driver reads as it reads wire-v2.json, and
// the calls that need a caller built from its description are left out for
// other callers.
func TestVersionSuiteLoadsAndResolves(t *testing.T) {
	suite, suiteRaw, versions, versionsRaw := loadBoth(t)
	if got := versions.replaced(); len(got) != 1 || !got["raw-step5-interface-version-suffix-on-undescribed-beats-body"] {
		t.Fatalf("the described run replaces %v, expected the one bare-suite vector whose outcome flips", got)
	}
	for _, set := range versions.Callers {
		for _, typed := range []bool{false, true} {
			calls, err := set.resolve(suite, suiteRaw, versionsRaw, typed)
			if err != nil {
				t.Fatalf("%s: %v", set.Caller, err)
			}
			nTyped := 0
			for _, v := range set.Vectors {
				if v.TypedCaller {
					nTyped++
				}
			}
			want := len(set.Refs) + len(set.Vectors)
			if !typed {
				want -= nTyped
			}
			if len(calls) != want {
				t.Fatalf("%s typed=%v: %d calls, expected %d", set.Caller, typed, len(calls), want)
			}
			file, err := writeCallFile(t.TempDir(), suite, calls)
			if err != nil {
				t.Fatalf("%s: %v", set.Caller, err)
			}
			raw, _ := os.ReadFile(file)
			if bytes.Contains(raw, []byte(`"declared"`)) || bytes.Contains(raw, []byte(`"typed_caller"`)) {
				t.Fatalf("%s: the driver's file carries a described-only member", set.Caller)
			}
		}
	}
	// The older caller never sends with_details: its calls are what a 1.1.0 build can make.
	older, err := versions.callerSet("1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	calls, _ := older.resolve(suite, suiteRaw, versionsRaw, true)
	for _, c := range calls {
		if _, has := c.Args["with_details"]; has {
			t.Errorf("%s: a 1.1.0 caller sends with_details", c.ID)
		}
	}
}

// TestVersionSuiteIsStrict: each mutation of the published file is refused.
func TestVersionSuiteIsStrict(t *testing.T) {
	suite, _, _, versionsRaw := loadBoth(t)
	for name, mutate := range map[string]func(map[string]any){
		"unknown top-level field": func(m map[string]any) { m["extra"] = true },
		"wrong format":            func(m map[string]any) { m["format"] = "build.caravanserai.rpc.vectors" },
		"wire version 1":          func(m map[string]any) { m["wireVersion"] = 1 },
		"provider not M.n.p":      func(m map[string]any) { m["provider"] = "1.2" },
		"unknown case field":      func(m map[string]any) { described(m)[0]["headers"] = map[string]any{} },
		"null header":             func(m map[string]any) { described(m)[0]["header"] = nil },
		"args and body size":      func(m map[string]any) { described(m)[0]["repeat_body_bytes"] = 10 },
		"no body":                 func(m map[string]any) { delete(described(m)[0], "args") },
		"error without code": func(m map[string]any) {
			c := described(m)[6]
			delete(c["expect"].(map[string]any), "code")
		},
		"ok without result":       func(m map[string]any) { delete(described(m)[0]["expect"].(map[string]any), "result") },
		"duplicate id":            func(m map[string]any) { described(m)[1]["id"] = described(m)[0]["id"] },
		"replaces on a bare case": func(m map[string]any) { bare(m)[0]["replaces"] = "raw-step5-missing-interface-header" },
		"replaces a call vector":  func(m map[string]any) { described(m)[0]["replaces"] = "call-ping" },
		"ref to an unknown id":    func(m map[string]any) { callers(m)[0]["refs"] = []any{"no-such-vector"} },
		"request hop not the caller's": func(m map[string]any) {
			callers(m)[1]["hops"].(map[string]any)["request"] = "Conformance@1.2.0"
		},
		"onward hop not the provider's": func(m map[string]any) {
			callers(m)[1]["hops"].(map[string]any)["onward"] = "Conformance@1.1.0"
		},
		"unknown call field": func(m map[string]any) { callVector(m, 0)["typed"] = true },
		"declared on an ok outcome": func(m map[string]any) {
			for _, raw := range callers(m)[0]["vectors"].([]any) {
				v := raw.(map[string]any)
				if v["expect"].(map[string]any)["outcome"] == "ok" {
					v["declared"] = true
					return
				}
			}
		},
		"call without args":       func(m map[string]any) { delete(callVector(m, 0), "args") },
		"two sets for one caller": func(m map[string]any) { callers(m)[1]["caller"] = "1.2.0" },
	} {
		t.Run(name, func(t *testing.T) {
			var m map[string]any
			if err := json.Unmarshal(versionsRaw, &m); err != nil {
				t.Fatal(err)
			}
			mutate(m)
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			s, err := ParseVersionSuite(raw)
			if err == nil {
				err = s.checkAgainst(suite)
			}
			if err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func described(m map[string]any) []map[string]any { return objects(m["described"]) }
func bare(m map[string]any) []map[string]any      { return objects(m["bare"]) }
func callers(m map[string]any) []map[string]any   { return objects(m["callers"]) }
func callVector(m map[string]any, set int) map[string]any {
	return callers(m)[set]["vectors"].([]any)[0].(map[string]any)
}
func objects(v any) []map[string]any {
	var out []map[string]any
	for _, e := range v.([]any) {
		out = append(out, e.(map[string]any))
	}
	return out
}

// TestIdentityInRefusal is the identity rule of a Step 5 refusal.
func TestIdentityInRefusal(t *testing.T) {
	const id = "Conformance@1.2.0"
	for _, tc := range []struct {
		message, sent string
		ok            bool
	}{
		{"incompatible caller version 1.3.0; provider serves Conformance@1.2.0", "Conformance@1.3.0", true},
		{"missing X-Caravan-Rpc-Interface header; provider serves Conformance@1.2.0", "", true},
		{"interface mismatch: provider serves Conformance@1.2.0", "Conformance", true},
		{"provider serves Conformance@1.2.0 (not Conformance@1.2.0)", "", false},
		{"provider serves Conformance@1.2.1", "", false},
		{"provider serves Conformance@1.2.01", "", false},
		{"provider serves Conformance@1.2.0.1", "", false},
		{"provider serves XConformance@1.2.0", "", false},
		{"provider serves Conformance@1.2.0-rc1", "", false},
		{"provider serves Conformance@1.2.0, caller sent Conformance@1.3.0", "Conformance@1.3.0", false},
		{"provider serves Conformance@1.2.0 to Conformance@1.2", "Conformance@1.2", false},
		// Incidental text is not an echo: "v" inside "version", "provider", "serves".
		{"caller version is not M.n.p; provider serves Conformance@1.2.0", "v", true},
		{"interface mismatch: provider serves Conformance@1.2.0", "v", true},
		{"incompatible caller version 1.3.0; provider serves Conformance@1.2.0", "1.3", true},
		// A genuine echo of the full header value, short and long, is caught.
		{"provider serves Conformance@1.2.0; got v", "v", false},
		{`provider serves Conformance@1.2.0, header "v"`, "v", false},
		{"bad header Conformance@1.2.0-rc1; provider serves Conformance@1.2.0", "Conformance@1.2.0-rc1", false},
		{"caller Conformance@1.2.9007199254740992 refused; provider serves Conformance@1.2.0", "Conformance@1.2.9007199254740992", false},
		// The bare name is a header value like any other: repeating it is an echo.
		{"provider serves Conformance@1.2.0, caller sent Conformance", "Conformance", false},
		{`provider serves Conformance@1.2.0; got "Conformance"`, "Conformance", false},
		{"Conformance is not served; provider serves Conformance@1.2.0", "Conformance", false},
		{"provider serves Conformance@1.2.0, caller sent Other", "Other", false},
		{"interface mismatch: provider serves Conformance@1.2.0", "Other", true},
	} {
		err := checkIdentityInRefusal(tc.message, id, tc.sent)
		if (err == nil) != tc.ok {
			t.Errorf("%q (sent %q): error %v, expected ok=%v", tc.message, tc.sent, err, tc.ok)
		}
	}
}

func readFixture(t *testing.T, version string) *description.Description {
	t.Helper()
	d, err := peer.LoadDescription(filepath.Join(descriptionsDir, "conformance-"+version+".interface.json"))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// TestOmittableFieldsCompareAbsentAsNull: in the described run an omittable
// field left out equals null; a required one left out does not.
func TestOmittableFieldsCompareAbsentAsNull(t *testing.T) {
	d := &describedRun{provider: readFixture(t, "1.2.0")}
	note := `{"items":[],"counts":{},"mode":"fast","record":{"name":"r","payload":"AA==","note":null}}`
	noNote := `{"items":[],"counts":{},"mode":"fast","record":{"name":"r","payload":"AA=="}}`
	if !d.resultEqual("echo_collections", json.RawMessage(note), json.RawMessage(noNote)) {
		t.Error("record.note absent did not equal null")
	}
	if resultEqual("echo_collections", json.RawMessage(note), json.RawMessage(noNote)) {
		t.Error("the bare comparison treated absent as null")
	}
	maybe := `{"s":"p","n":1,"f":0.5,"flag":true,"maybe":null}`
	noMaybe := `{"s":"p","n":1,"f":0.5,"flag":true}`
	if d.resultEqual("echo_scalars", json.RawMessage(maybe), json.RawMessage(noMaybe)) {
		t.Error("a required nullable field left out equaled null")
	}
}

// TestFixtureDescriptions: the three fixture descriptions are accepted, state
// Conformance at 1.1.0, 1.2.0 and 1.3.0, and each step is a change
// wire/interface.md §9 allows in a minor version.
func TestFixtureDescriptions(t *testing.T) {
	var prev *description.Description
	for _, v := range []string{"1.1.0", "1.2.0", "1.3.0"} {
		d := readFixture(t, v)
		if d.Identity() != "Conformance@"+v {
			t.Fatalf("fixture %s states %s", v, d.Identity())
		}
		t.Logf("%s %s", d.Identity(), d.Digest)
		if prev != nil {
			if err := minorStep(prev, d); err != nil {
				t.Errorf("%s to %s: %v", prev.Identity(), d.Identity(), err)
			}
		}
		prev = d
	}
	one, two := readFixture(t, "1.1.0"), readFixture(t, "1.2.0")
	if len(one.Errors) != 0 {
		t.Error("1.1.0 declares errors")
	}
	m, _ := two.Method("fail_logical")
	if strings.Join(m.Errors, ",") != "CardDeclined,LimitExceeded" {
		t.Errorf("1.2.0 fail_logical lists %v", m.Errors)
	}
	if e, _ := two.Error("LimitExceeded"); e.Details != nil {
		t.Error("LimitExceeded has a details type")
	}
	if e, _ := two.Error("CardDeclined"); e.Details == nil || e.Details.Ref != "CardDeclinedDetails" {
		t.Error("CardDeclined's details are not CardDeclinedDetails")
	}
	// A change of another kind is refused by the check (the check's own control).
	if minorStep(two, one) == nil {
		t.Error("removing a declared error passed as a minor change")
	}
}

// minorStep reports whether next differs from prev only as wire/interface.md
// §9 allows in a minor version: same name and major, a higher minor; methods,
// parameters, results and declared errors kept; only optional parameters added
// at the end, methods added, errors added to a method, and the named types and
// declared errors those bring.
func minorStep(prev, next *description.Description) error {
	if prev.Name != next.Name || prev.Version.Major != next.Version.Major || next.Version.Minor <= prev.Version.Minor {
		return errorf("%s to %s is not a minor step", prev.Identity(), next.Identity())
	}
	for _, pm := range prev.Methods {
		nm, ok := next.Method(pm.Name)
		if !ok {
			return errorf("method %s removed", pm.Name)
		}
		if len(nm.Params) < len(pm.Params) {
			return errorf("%s: parameters removed", pm.Name)
		}
		for i, p := range pm.Params {
			q := nm.Params[i]
			if p.Name != q.Name || !typeEqual(p.Schema, q.Schema) || string(p.Default) != string(q.Default) {
				return errorf("%s: parameter %s changed", pm.Name, p.Name)
			}
		}
		for _, q := range nm.Params[len(pm.Params):] {
			if !q.Optional() {
				return errorf("%s: added parameter %s has no default", pm.Name, q.Name)
			}
		}
		if (pm.Result == nil) != (nm.Result == nil) || (pm.Result != nil && !typeEqual(*pm.Result, *nm.Result)) {
			return errorf("%s: result changed", pm.Name)
		}
		for _, e := range pm.Errors {
			if !contains(nm.Errors, e) {
				return errorf("%s: error %s removed", pm.Name, e)
			}
		}
	}
	for _, pe := range prev.Errors {
		ne, ok := next.Error(pe.Name)
		if !ok || (pe.Details == nil) != (ne.Details == nil) || (pe.Details != nil && !typeEqual(*pe.Details, *ne.Details)) {
			return errorf("declared error %s changed", pe.Name)
		}
	}
	for _, pt := range prev.Types {
		nt, ok := next.Type(pt.Name)
		if !ok || pt.Kind != nt.Kind || strings.Join(pt.Values, ",") != strings.Join(nt.Values, ",") || len(pt.Fields) != len(nt.Fields) {
			return errorf("named type %s changed", pt.Name)
		}
		for i, f := range pt.Fields {
			g := nt.Fields[i]
			if f.Name != g.Name || f.Required != g.Required || !typeEqual(f.Type, g.Type) {
				return errorf("named type %s: field %s changed", pt.Name, f.Name)
			}
		}
	}
	return nil
}

func typeEqual(a, b description.Type) bool {
	if a.Kind != b.Kind || a.Nullable != b.Nullable || a.Ref != b.Ref || (a.Elem == nil) != (b.Elem == nil) {
		return false
	}
	return a.Elem == nil || typeEqual(*a.Elem, *b.Elem)
}

func contains(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}
	return false
}

func errorf(format string, args ...any) error { return fmt.Errorf(format, args...) }

// TestDescribedArgumentPresence: in the described run a recorded argument is
// compared by the caller's description (an omittable struct field equal absent
// or null); the bare comparison, a required field left out and a defaulted
// argument that was to be left out still fail.
func TestDescribedArgumentPresence(t *testing.T) {
	desc := readFixture(t, "1.2.0")
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	h.Set(wire.HeaderWireVersion, wire.Version)
	h.Set(wire.HeaderInterface, desc.Identity())
	request := func(method, args string) peer.RecordedRequest {
		return peer.RecordedRequest{Method: http.MethodPost, Path: wire.PathPrefix + peer.InterfaceName + "/" + method, Headers: h, RawBody: []byte(`{"args":` + args + `}`)}
	}
	vector := func(method, args string, omit ...string) peer.Vector {
		var a map[string]json.RawMessage
		if err := json.Unmarshal([]byte(args), &a); err != nil {
			t.Fatal(err)
		}
		return peer.Vector{ID: "v", Method: method, Args: a, OmitArgs: omit}
	}
	check := func(v peer.Vector, req peer.RecordedRequest, d *description.Description) error {
		return verifyRecordedCallRequestAs(&peer.VectorSuite{}, v, req, desc.Identity(), d)
	}
	noNote := vector("echo_collections", `{"items":[],"counts":{},"mode":"fast","record":{"name":"r","payload":"AA=="}}`)
	for _, sent := range []string{
		`{"items":[],"counts":{},"mode":"fast","record":{"name":"r","payload":"AA=="}}`,
		`{"items":[],"counts":{},"mode":"fast","record":{"name":"r","payload":"AA==","note":null}}`,
	} {
		if err := check(noNote, request("echo_collections", sent), desc); err != nil {
			t.Errorf("omittable record.note sent as %s: %v", sent, err)
		}
	}
	withNull := request("echo_collections", `{"items":[],"counts":{},"mode":"fast","record":{"name":"r","payload":"AA==","note":null}}`)
	if check(noNote, withNull, nil) == nil {
		t.Error("the bare comparison treated an absent field as null")
	}
	if check(noNote, request("echo_collections", `{"items":[],"counts":{},"mode":"fast","record":{"payload":"AA==","note":null}}`), desc) == nil {
		t.Error("a required field (record.name) left out passed")
	}
	if check(noNote, request("echo_collections", `{"items":[],"counts":{},"mode":"fast","record":{"name":"r","payload":"AA==","note":"x"}}`), desc) == nil {
		t.Error("record.note with a value passed as absent")
	}
	scalars := vector("echo_scalars", `{"s":"p","n":1,"f":0.5,"flag":true,"maybe":null}`)
	if check(scalars, request("echo_scalars", `{"s":"p","n":1,"f":0.5,"flag":true}`), desc) == nil {
		t.Error("the required nullable maybe left out passed")
	}
	// A required nullable struct field left out fails; an omittable one passes.
	// Conformance has no such argument field, so a small description states one.
	loose := `{"$defs":{"Rec":{"additionalProperties":false,"properties":{"extra":{"type":["string","null"]},"name":{"type":"string"},"note":{"type":["string","null"]}},"required":["name","note"],"type":"object"}},"format":"build.caravanserai.interface","methods":[{"name":"echo_collections","params":[{"name":"record","schema":{"items":{"$ref":"#/$defs/Rec"},"type":"array"}}]}],"name":"Conformance","schemaVersion":"0.1.0","version":"1.2.0"}`
	formatted, err := description.Format([]byte(loose))
	if err != nil {
		t.Fatalf("format the small description: %v", err)
	}
	small, err := description.Read(formatted)
	if err != nil {
		t.Fatalf("read the small description: %v", err)
	}
	recs := vector("echo_collections", `{"record":[{"name":"r","note":null,"extra":null}]}`)
	if err := check(recs, request("echo_collections", `{"record":[{"name":"r","note":null}]}`), small); err != nil {
		t.Errorf("omittable extra left out inside a list: %v", err)
	}
	if check(recs, request("echo_collections", `{"record":[{"name":"r","extra":null}]}`), small) == nil {
		t.Error("the required nullable note left out inside a list passed")
	}
	defaults := vector("echo_optional", `{"req":"only-required"}`, "label")
	if err := check(defaults, request("echo_optional", `{"req":"only-required"}`), desc); err != nil {
		t.Errorf("defaulted argument left out: %v", err)
	}
	if err := check(defaults, request("echo_optional", `{"req":"only-required","label":"default"}`), desc); err == nil || !strings.Contains(err.Error(), "omitted argument") {
		t.Errorf("a defaulted argument listed in omit_args was sent and passed: %v", err)
	}
}

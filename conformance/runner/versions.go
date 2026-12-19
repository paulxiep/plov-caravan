package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/paulxiep/caravan/conformance/peer"
	"github.com/paulxiep/caravan/conformance/wire/description"
)

// VersionSuite mirrors conformance/vectors/versions.json: what the described
// run needs beyond the published bare suite, vectors/wire-v2.json.
type VersionSuite struct {
	Format      string `json:"format"`
	WireVersion int    `json:"wireVersion"`
	// Interface is the described interface, "Conformance".
	Interface string `json:"interface"`
	// Provider is the version of the provider the cases are written for.
	Provider string `json:"provider"`
	// Described are requests the runner sends to a described provider.
	Described []ProviderCase `json:"described"`
	// Bare are requests the runner sends to an undescribed provider.
	Bare []ProviderCase `json:"bare"`
	// Callers are the call sets, one per caller version, kept apart.
	Callers []CallerSet `json:"callers"`
}

// ProviderCase is one request the runner sends itself, with the interface
// header it states, and the answer the provider must give.
type ProviderCase struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Method      string `json:"method"`
	// Header is the X-Caravan-Rpc-Interface value; nil sends no header.
	Header *string `json:"header,omitempty"`
	// Args is sent as {"args": Args}. Exactly one of Args and RepeatBodyBytes.
	Args map[string]json.RawMessage `json:"args,omitempty"`
	// RepeatBodyBytes builds {"args":{"pad":"aaa…"}} with that many "a"s, as
	// in the bare suite.
	RepeatBodyBytes int `json:"repeat_body_bytes,omitempty"`
	// Replaces names the bare-suite vector this case stands for in the
	// described run (the one vector whose outcome differs there).
	Replaces string         `json:"replaces,omitempty"`
	Expect   ProviderExpect `json:"expect"`
}

// ProviderExpect is the answer a ProviderCase expects. Outcome "ok" needs
// status 200 and a result; "error" needs a code (status 200 for a logical
// error). Details "null" asserts that the answer has no details key.
type ProviderExpect struct {
	Outcome string          `json:"outcome"`
	Status  int             `json:"status"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Details json.RawMessage `json:"details,omitempty"`
}

// CallerSet is what one caller version calls and the header expected on
// each hop.
type CallerSet struct {
	Caller      string `json:"caller"`
	Description string `json:"description"`
	Hops        Hops   `json:"hops"`
	// Refs are call vectors of the bare suite, by id, run as this caller.
	Refs []string `json:"refs"`
	// Vectors are this caller's own call vectors.
	Vectors []DescribedCall `json:"vectors"`
}

// Hops is the expected X-Caravan-Rpc-Interface on each recorded request: the
// caller's on its own request, the provider's on its onward echo_trace call.
type Hops struct {
	Request string `json:"request"`
	Onward  string `json:"onward"`
}

// DescribedCall is a call vector of the bare suite's shape with two
// expectations only a caller built from its description can meet.
type DescribedCall struct {
	peer.Vector
	// Declared, on a remote error, says whether a caller built from its
	// description receives the declared (typed) error or the generic remote
	// error. Asserted on the driver's "declared" outcome field.
	Declared *bool `json:"declared,omitempty"`
	// TypedCaller marks a call whose expected outcome needs a caller that
	// decodes by its description; other drivers do not run it.
	TypedCaller bool `json:"typed_caller,omitempty"`
}

// resolvedCall is one call of a call set, ready to give to a driver.
type resolvedCall struct {
	peer.Vector
	Declared    *bool
	TypedCaller bool
	raw         json.RawMessage // the vector in the bare suite's shape
}

const versionSuiteFormat = "build.caravanserai.rpc.versions"

var methodNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// LoadVersionSuite reads, strictly decodes and validates versions.json.
func LoadVersionSuite(path string) (*VersionSuite, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseVersionSuite(raw)
}

// ParseVersionSuite strictly decodes and validates a versions.json payload:
// unknown fields, a null where a value belongs and trailing data are refused.
func ParseVersionSuite(raw []byte) (*VersionSuite, error) {
	if err := refuseNulls(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var s VersionSuite
	if err := dec.Decode(&s); err != nil {
		return nil, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("trailing data after versions suite JSON")
	}
	if err := s.validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

// refuseNulls refuses a null member outside "args", "result" and "details",
// where null is a value; elsewhere a null would read as "absent".
func refuseNulls(raw []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return errors.New("versions suite must be a JSON object")
	}
	var walk func(path string, v json.RawMessage) error
	walk = func(path string, v json.RawMessage) error {
		t := bytes.TrimSpace(v)
		switch {
		case bytes.Equal(t, []byte("null")):
			return fmt.Errorf("%s: null is not a value here", path)
		case len(t) > 0 && t[0] == '{':
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(t, &obj); err != nil {
				return err
			}
			for k, sub := range obj {
				if k == "args" || k == "result" || k == "details" {
					continue
				}
				if err := walk(path+"."+k, sub); err != nil {
					return err
				}
			}
		case len(t) > 0 && t[0] == '[':
			var arr []json.RawMessage
			if err := json.Unmarshal(t, &arr); err != nil {
				return err
			}
			for i, sub := range arr {
				if err := walk(fmt.Sprintf("%s[%d]", path, i), sub); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk("versions", raw)
}

func (s *VersionSuite) validate() error {
	if s.Format != versionSuiteFormat {
		return fmt.Errorf("unsupported versions suite format %q (expected %q)", s.Format, versionSuiteFormat)
	}
	if s.WireVersion != 2 {
		return fmt.Errorf("unsupported wireVersion %d (expected 2)", s.WireVersion)
	}
	if s.Interface != peer.InterfaceName {
		return fmt.Errorf("versions suite describes %q, not %s", s.Interface, peer.InterfaceName)
	}
	if _, err := description.ParseVersion(s.Provider); err != nil {
		return fmt.Errorf("provider version %q: %v", s.Provider, err)
	}
	if len(s.Described) == 0 || len(s.Bare) == 0 || len(s.Callers) == 0 {
		return errors.New("versions suite needs described, bare and callers entries")
	}
	ids := map[string]struct{}{}
	seen := func(id string) error {
		if strings.TrimSpace(id) == "" {
			return errors.New("missing id")
		}
		if _, dup := ids[id]; dup {
			return fmt.Errorf("duplicate id %q", id)
		}
		ids[id] = struct{}{}
		return nil
	}
	for i, c := range s.Described {
		if err := seen(c.ID); err != nil {
			return fmt.Errorf("described[%d]: %w", i, err)
		}
		if err := c.validate(); err != nil {
			return err
		}
	}
	for i, c := range s.Bare {
		if err := seen(c.ID); err != nil {
			return fmt.Errorf("bare[%d]: %w", i, err)
		}
		if err := c.validate(); err != nil {
			return err
		}
		if c.Replaces != "" {
			return fmt.Errorf("%s: replaces is only valid on a described case", c.ID)
		}
	}
	callers := map[string]struct{}{}
	for i, set := range s.Callers {
		if _, err := description.ParseVersion(set.Caller); err != nil {
			return fmt.Errorf("callers[%d]: caller version %q: %v", i, set.Caller, err)
		}
		if _, dup := callers[set.Caller]; dup {
			return fmt.Errorf("callers[%d]: a second call set for %s", i, set.Caller)
		}
		callers[set.Caller] = struct{}{}
		if strings.TrimSpace(set.Description) == "" {
			return fmt.Errorf("callers[%d]: description is required", i)
		}
		if want := s.Interface + "@" + set.Caller; set.Hops.Request != want {
			return fmt.Errorf("callers[%d]: hops.request is %q, expected the caller's identity %q", i, set.Hops.Request, want)
		}
		if want := s.Interface + "@" + s.Provider; set.Hops.Onward != want {
			return fmt.Errorf("callers[%d]: hops.onward is %q, expected the provider's identity %q", i, set.Hops.Onward, want)
		}
		if len(set.Refs)+len(set.Vectors) == 0 {
			return fmt.Errorf("callers[%d]: no calls", i)
		}
		refs := map[string]struct{}{}
		for _, id := range set.Refs {
			if _, dup := refs[id]; dup {
				return fmt.Errorf("callers[%d]: %q referred to twice", i, id)
			}
			refs[id] = struct{}{}
		}
		vecs := make([]peer.Vector, len(set.Vectors))
		for j, v := range set.Vectors {
			if err := seen(v.ID); err != nil {
				return fmt.Errorf("callers[%d].vectors[%d]: %w", i, j, err)
			}
			if v.Kind != "call" {
				return fmt.Errorf("%s: a call set holds call vectors only, got kind %q", v.ID, v.Kind)
			}
			if v.Declared != nil && (v.Expect.Outcome != "error" || v.Expect.Category != "remote") {
				return fmt.Errorf("%s: declared is only valid on a remote error", v.ID)
			}
			vecs[j] = v.Vector
		}
		if len(vecs) > 0 {
			// The bare suite's rules apply to each call as they stand.
			if err := peer.ValidateVectorSuite(&peer.VectorSuite{
				Format: "build.caravanserai.rpc.vectors", WireVersion: 2, MaxBodyBytes: 1, Vectors: vecs,
			}); err != nil {
				return fmt.Errorf("callers[%d]: %w", i, err)
			}
		}
	}
	return nil
}

func (c ProviderCase) validate() error {
	if strings.TrimSpace(c.Description) == "" {
		return fmt.Errorf("%s: description is required", c.ID)
	}
	if !methodNamePattern.MatchString(c.Method) {
		return fmt.Errorf("%s: method %q is not a wire method name", c.ID, c.Method)
	}
	if (c.Args == nil) == (c.RepeatBodyBytes <= 0) {
		return fmt.Errorf("%s: give exactly one of args and a positive repeat_body_bytes", c.ID)
	}
	if c.Header != nil && strings.ContainsAny(*c.Header, "\r\n") {
		return fmt.Errorf("%s: header holds a line break", c.ID)
	}
	e := c.Expect
	if e.Status <= 0 {
		return fmt.Errorf("%s: expect.status must be positive", c.ID)
	}
	switch e.Outcome {
	case "ok":
		if e.Status != 200 || len(e.Result) == 0 || e.Code != "" || e.Message != "" || len(e.Details) > 0 {
			return fmt.Errorf("%s: an ok outcome needs status 200 and a result, and no error fields", c.ID)
		}
	case "error":
		if strings.TrimSpace(e.Code) == "" || len(e.Result) > 0 {
			return fmt.Errorf("%s: an error outcome needs a code and no result", c.ID)
		}
	default:
		return fmt.Errorf("%s: invalid expect.outcome %q", c.ID, e.Outcome)
	}
	return nil
}

// checkAgainst checks what the versions suite refers to in the bare suite:
// every ref names a call vector, every replaced vector is a server-raw one,
// and no id is used by both.
func (s *VersionSuite) checkAgainst(suite *peer.VectorSuite) error {
	byID := make(map[string]peer.Vector, len(suite.Vectors))
	for _, v := range suite.Vectors {
		byID[v.ID] = v
	}
	for _, c := range append(append([]ProviderCase(nil), s.Described...), s.Bare...) {
		if _, clash := byID[c.ID]; clash {
			return fmt.Errorf("versions case %q has the id of a bare-suite vector", c.ID)
		}
		if c.Replaces != "" {
			if v, ok := byID[c.Replaces]; !ok || v.Kind != "server-raw" {
				return fmt.Errorf("%s: replaces %q, which is not a server-raw vector of the bare suite", c.ID, c.Replaces)
			}
		}
	}
	for _, set := range s.Callers {
		seenRef := make(map[string]bool, len(set.Refs))
		for _, id := range set.Refs {
			if v, ok := byID[id]; !ok || v.Kind != "call" {
				return fmt.Errorf("call set %s refers to %q, which is not a call vector of the bare suite", set.Caller, id)
			}
			if seenRef[id] {
				return fmt.Errorf("call set %s refers to %q more than once", set.Caller, id)
			}
			seenRef[id] = true
		}
		if set.Caller == s.Provider {
			for _, v := range suite.Vectors {
				if v.Kind == "call" && !seenRef[v.ID] {
					return fmt.Errorf("call set %s is missing bare call vector %q in refs", set.Caller, v.ID)
				}
			}
		}
		for _, v := range set.Vectors {
			if _, clash := byID[v.ID]; clash {
				return fmt.Errorf("call set %s: vector %q has the id of a bare-suite vector", set.Caller, v.ID)
			}
		}
	}
	return nil
}

// replaced lists the bare-suite vectors the described run does not send,
// each stood for by a described case.
func (s *VersionSuite) replaced() map[string]bool {
	out := map[string]bool{}
	for _, c := range s.Described {
		if c.Replaces != "" {
			out[c.Replaces] = true
		}
	}
	return out
}

// callerSet returns the call set of a caller version.
func (s *VersionSuite) callerSet(version string) (*CallerSet, error) {
	for i := range s.Callers {
		if s.Callers[i].Caller == version {
			return &s.Callers[i], nil
		}
	}
	return nil, fmt.Errorf("versions suite has no call set for a %s@%s caller", s.Interface, version)
}

// resolve returns a call set's calls in order, the bare suite's referred
// vectors first, each with its bytes in the bare suite's vector shape (the
// two described-only members left out) so any driver reads them as it reads
// wire-v2.json. Calls only a typed caller can meet are left out unless typed.
func (set *CallerSet) resolve(suite *peer.VectorSuite, suiteRaw, versionsRaw []byte, typed bool) ([]resolvedCall, error) {
	wireRaw, err := rawVectors(suiteRaw, nil)
	if err != nil {
		return nil, err
	}
	ownRaw, err := rawCallerVectors(versionsRaw, set.Caller)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]peer.Vector, len(suite.Vectors))
	for _, v := range suite.Vectors {
		byID[v.ID] = v
	}
	var out []resolvedCall
	for _, id := range set.Refs {
		v, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("call set %s refers to unknown vector %q", set.Caller, id)
		}
		out = append(out, resolvedCall{Vector: v, raw: wireRaw[id]})
	}
	for _, v := range set.Vectors {
		if v.TypedCaller && !typed {
			continue
		}
		out = append(out, resolvedCall{Vector: v.Vector, Declared: v.Declared, TypedCaller: v.TypedCaller, raw: ownRaw[v.ID]})
	}
	return out, nil
}

// rawVectors maps each vector's id to its bytes, with the named members removed.
func rawVectors(raw []byte, drop []string) (map[string]json.RawMessage, error) {
	var top struct {
		Vectors []map[string]json.RawMessage `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	return indexRaw(top.Vectors, drop)
}

func rawCallerVectors(raw []byte, caller string) (map[string]json.RawMessage, error) {
	var top struct {
		Callers []struct {
			Caller  string                       `json:"caller"`
			Vectors []map[string]json.RawMessage `json:"vectors"`
		} `json:"callers"`
	}
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	for _, set := range top.Callers {
		if set.Caller == caller {
			return indexRaw(set.Vectors, []string{"declared", "typed_caller"})
		}
	}
	return nil, fmt.Errorf("no call set for %s", caller)
}

func indexRaw(vectors []map[string]json.RawMessage, drop []string) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(vectors))
	for _, v := range vectors {
		var id string
		if err := json.Unmarshal(v["id"], &id); err != nil {
			return nil, err
		}
		for _, k := range drop {
			delete(v, k)
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		out[id] = b
	}
	return out, nil
}

// writeCallFile writes calls as a vector suite in the bare suite's format,
// the file a driver reads with --vectors in the described run.
func writeCallFile(dir string, suite *peer.VectorSuite, calls []resolvedCall) (string, error) {
	vectors := make([]json.RawMessage, len(calls))
	for i, c := range calls {
		vectors[i] = c.raw
	}
	body, err := json.MarshalIndent(map[string]any{
		"format":       suite.Format,
		"wireVersion":  suite.WireVersion,
		"sharedToken":  suite.SharedToken,
		"maxBodyBytes": suite.MaxBodyBytes,
		"vectors":      vectors,
	}, "", "  ")
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "calls-*.json")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.Write(append(body, '\n')); err != nil {
		return "", err
	}
	// The file must read back as a valid suite of the bare format.
	if _, err := peer.LoadVectorSuite(f.Name()); err != nil {
		return "", fmt.Errorf("call file for the driver: %w", err)
	}
	return f.Name(), nil
}

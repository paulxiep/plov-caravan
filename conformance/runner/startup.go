package main

// Start-up contract vectors (vectors/startup.json) and the runner's process
// mode (--startup-cmd). The runner only observes: it starts a fresh child per
// process case with exactly the case's settings, drives it through the
// process-driver protocol (startup-driver.md), sends signals, probes health
// and RPC, and checks what it saw. It holds no start-up runtime of its own.
// With --description the process mode sends the provider's identity for the
// interface Conformance (processRun.interfaceHeader). The pair mode, which
// reuses the child handling below, is in startup_pair.go.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/paulxiep/caravan/conformance/wire"
	"github.com/paulxiep/caravan/conformance/wire/description"
)

const startupFormat = "build.caravanserai.rpc.startup-vectors"

var (
	startupInterfaceRE = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)
	startupSuffixRE    = regexp.MustCompile(`^[A-Z0-9_]+$`)
	startupSettingRE   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	startupPortRE      = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)
	startupPlaceholder = regexp.MustCompile(`\{[a-z0-9]*\}`)
)

// Refusal codes, in the order the resolver checks them (startup-v2.md §11).
var startupRefusalCodes = map[string]bool{
	"role-invalid": true, "bind-invalid": true, "bind-missing": true, "bind-conflict": true,
	"no-provider": true, "token-missing": true, "token-invalid": true, "auth-invalid": true,
	"auth-provider-on-http": true, "peers-invalid": true, "indirection-unset": true,
	"setting-collision": true, "body-limit-invalid": true, "type-unsupported": true,
	"description-invalid": true, "description-mismatch": true, "signals-unavailable": true,
}

var startupSnapshotKeys = map[string]bool{
	"role": true, "served": true, "bind": true, "auth": true,
	"maxBodyBytes": true, "callees": true, "clients": true,
}

// StartupSuite is the decoded vectors/startup.json.
type StartupSuite struct {
	Format      string         `json:"format"`
	WireVersion int            `json:"wireVersion"`
	Casing      []CasingCase   `json:"casing"`
	Resolve     []ResolveCase  `json:"resolve"`
	Process     []ProcessCase  `json:"process"`
	Sequence    []SequenceCase `json:"sequence"`
	Pair        []PairCase     `json:"pair"`
}

type CasingCase struct {
	Interface string `json:"interface"`
	Suffix    string `json:"suffix"`
}

type Registration struct {
	Interface string          `json:"interface"`
	Provided  *bool           `json:"provided"`
	Version   json.RawMessage `json:"version"`
}

type ExplicitClient struct {
	URL       *string `json:"url"`
	Token     *string `json:"token"`
	TimeoutMS *int    `json:"timeout_ms"`
}

type ExplicitServe struct {
	Interfaces   []string `json:"interfaces"`
	Port         *int     `json:"port"`
	Host         *string  `json:"host"`
	MaxBodyBytes *int     `json:"maxBodyBytes"`
}

type ExplicitMount struct {
	Interfaces []string `json:"interfaces"`
}

type Explicit struct {
	Clients map[string]ExplicitClient `json:"clients"`
	Serve   *ExplicitServe            `json:"serve"`
	Mount   *ExplicitMount            `json:"mount"`
}

type ResolveExpect struct {
	Outcome  string                     `json:"outcome"`
	Snapshot map[string]json.RawMessage `json:"snapshot"`
	Code     string                     `json:"code"`
	Names    []string                   `json:"names"`
}

// ResolveCase is one resolve. Serving, in phase client only, lists the
// interfaces the process serves now; absent means serving has not begun.
type ResolveCase struct {
	ID            string            `json:"id"`
	Description   string            `json:"description"`
	Runtime       string            `json:"runtime"`
	Phase         string            `json:"phase"`
	Serving       []string          `json:"serving"`
	Settings      map[string]string `json:"settings"`
	Registrations []Registration    `json:"registrations"`
	Explicit      *Explicit         `json:"explicit"`
	Expect        ResolveExpect     `json:"expect"`
}

// SequenceCase resolves several times in one process, in order. The settings
// are read at the first step and never again: an environment step changes the
// environment, which every later resolve must ignore. A register step adds a
// registration, or replaces the one with the same interface (a later provide).
type SequenceCase struct {
	ID            string            `json:"id"`
	Description   string            `json:"description"`
	Runtime       string            `json:"runtime"`
	Settings      map[string]string `json:"settings"`
	Registrations []Registration    `json:"registrations"`
	Steps         []SequenceStep    `json:"steps"`
}

// SequenceStep has exactly one of Environment, Register and Resolve.
type SequenceStep struct {
	Environment map[string]string `json:"environment"`
	Register    []Registration    `json:"register"`
	Resolve     *SequenceResolve  `json:"resolve"`
}

type SequenceResolve struct {
	Phase    string        `json:"phase"`
	Explicit *Explicit     `json:"explicit"`
	Expect   ResolveExpect `json:"expect"`
}

// Step is one process-case step; exactly one of Wait, Control, Observe, Call
// and Signal is set.
type Step struct {
	Wait      string                     `json:"wait"`
	Fields    map[string]json.RawMessage `json:"fields"`
	Control   string                     `json:"control"`
	Observe   string                     `json:"observe"`
	Status    int                        `json:"status"`
	Token     *string                    `json:"token"`
	Interface string                     `json:"interface"`
	Code      string                     `json:"code"`
	Call      string                     `json:"call"`
	Signal    string                     `json:"signal"`
}

type ExpectedRefusal struct {
	Code  string   `json:"code"`
	Names []string `json:"names"`
}

type ProcessExpect struct {
	Exit        *int             `json:"exit"`
	MainEntered *bool            `json:"mainEntered"`
	Bound       *string          `json:"bound"`
	Refusal     *ExpectedRefusal `json:"refusal"`
}

type ProcessCase struct {
	ID          string            `json:"id"`
	Description string            `json:"description"`
	Entry       string            `json:"entry"`
	Args        []string          `json:"args"`
	Settings    map[string]string `json:"settings"`
	Steps       []Step            `json:"steps"`
	Expect      ProcessExpect     `json:"expect"`
}

// LoadStartupSuite reads and strictly validates a start-up vector file.
func LoadStartupSuite(path string) (*StartupSuite, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseStartupSuite(raw)
}

// ParseStartupSuite strictly decodes and validates start-up vectors: unknown
// fields, duplicate ids, unknown runtimes, phases, steps and refusal codes
// reject the whole suite.
func ParseStartupSuite(raw []byte) (*StartupSuite, error) {
	if err := checkStartupNulls(raw); err != nil {
		return nil, err
	}
	if err := requireStartupKeys(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var suite StartupSuite
	if err := dec.Decode(&suite); err != nil {
		return nil, fmt.Errorf("startup vectors: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("startup vectors: trailing data after JSON")
	}
	if err := ValidateStartupSuite(&suite); err != nil {
		return nil, err
	}
	return &suite, nil
}

// startupNullable names the only keys whose value may be null, each with a
// meaning of its own: a registration's version, a process case's bound and
// refusal, a snapshot's bind, auth and maxBodyBytes, a token (a snapshot
// callee's, or a process step's: no Authorization field), a pair case's
// observed authorization (no field) and an ok outcome's result.
var startupNullable = map[string]bool{
	"version": true, "bound": true, "refusal": true, "bind": true, "auth": true,
	"maxBodyBytes": true, "token": true, "authorization": true, "result": true,
}

// startupFreeValues name the keys whose values are compared as JSON and never
// decoded: a wait step's fields and an expected result.
var startupFreeValues = map[string]bool{"fields": true, "result": true}

// checkStartupNulls rejects null wherever the struct decode would read it as
// a zero value: anywhere outside startupNullable, in any array, and as any
// setting's value (settings and environment values must be strings).
func checkStartupNulls(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return fmt.Errorf("startup vectors: %w", err)
	}
	return walkStartupNulls(doc, "startup vectors", false, false)
}

// Under an "explicit" key (a resolve's arguments) no value is ever null: an
// omitted argument is an absent key, whatever its name means elsewhere.
func walkStartupNulls(v any, path string, stringValues, inExplicit bool) error {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			p := path + "." + k
			if stringValues {
				if _, ok := child.(string); !ok {
					return fmt.Errorf("%s must be a string", p)
				}
				continue
			}
			if child == nil {
				if inExplicit || !startupNullable[k] {
					return fmt.Errorf("%s must not be null", p)
				}
				continue
			}
			if startupFreeValues[k] {
				continue
			}
			if err := walkStartupNulls(child, p, k == "settings" || k == "environment", inExplicit || k == "explicit"); err != nil {
				return err
			}
		}
	case []any:
		for i, child := range x {
			p := fmt.Sprintf("%s[%d]", path, i)
			if child == nil {
				return fmt.Errorf("%s must not be null", p)
			}
			if err := walkStartupNulls(child, p, false, inExplicit); err != nil {
				return err
			}
		}
	}
	return nil
}

// requireStartupKeys checks the fields whose absence a struct decode cannot see.
func requireStartupKeys(raw []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return errors.New("startup vectors must be a JSON object")
	}
	for _, key := range []string{"format", "wireVersion", "casing", "resolve", "process", "sequence"} {
		if v, ok := top[key]; !ok || isNull(v) {
			return fmt.Errorf("startup vectors missing required field %q", key)
		}
	}
	// The pair section is optional: only pair mode needs it.
	if pair, ok := top["pair"]; ok {
		if err := requirePairKeys(pair); err != nil {
			return err
		}
	}
	var resolve []map[string]json.RawMessage
	if err := json.Unmarshal(top["resolve"], &resolve); err != nil {
		return errors.New(`startup vectors: "resolve" must be an array of objects`)
	}
	for i, rc := range resolve {
		for _, key := range []string{"id", "description", "runtime", "phase", "settings", "registrations", "expect"} {
			if v, ok := rc[key]; !ok || isNull(v) {
				return fmt.Errorf("resolve[%d]: missing required field %q", i, key)
			}
		}
		if err := requireRegistrationKeys(rc["registrations"]); err != nil {
			return fmt.Errorf("resolve[%d].%w", i, err)
		}
	}
	var sequence []map[string]json.RawMessage
	if err := json.Unmarshal(top["sequence"], &sequence); err != nil {
		return errors.New(`startup vectors: "sequence" must be an array of objects`)
	}
	for i, sc := range sequence {
		for _, key := range []string{"id", "description", "runtime", "settings", "registrations", "steps"} {
			if v, ok := sc[key]; !ok || isNull(v) {
				return fmt.Errorf("sequence[%d]: missing required field %q", i, key)
			}
		}
		if err := requireRegistrationKeys(sc["registrations"]); err != nil {
			return fmt.Errorf("sequence[%d].%w", i, err)
		}
		var steps []map[string]json.RawMessage
		if err := json.Unmarshal(sc["steps"], &steps); err != nil {
			return fmt.Errorf("sequence[%d]: steps must be an array of objects", i)
		}
		for j, st := range steps {
			if reg, ok := st["register"]; ok {
				if err := requireRegistrationKeys(reg); err != nil {
					return fmt.Errorf("sequence[%d].steps[%d].%w", i, j, err)
				}
			}
			if res, ok := st["resolve"]; ok {
				var r map[string]json.RawMessage
				if err := json.Unmarshal(res, &r); err != nil || r == nil {
					return fmt.Errorf("sequence[%d].steps[%d]: resolve must be an object", i, j)
				}
				for _, key := range []string{"phase", "expect"} {
					if v, ok := r[key]; !ok || isNull(v) {
						return fmt.Errorf("sequence[%d].steps[%d].resolve: missing required field %q", i, j, key)
					}
				}
			}
		}
	}
	var process []map[string]json.RawMessage
	if err := json.Unmarshal(top["process"], &process); err != nil {
		return errors.New(`startup vectors: "process" must be an array of objects`)
	}
	for i, pc := range process {
		for _, key := range []string{"id", "description", "entry", "settings", "steps", "expect"} {
			if v, ok := pc[key]; !ok || isNull(v) {
				return fmt.Errorf("process[%d]: missing required field %q", i, key)
			}
		}
		var expect map[string]json.RawMessage
		if err := json.Unmarshal(pc["expect"], &expect); err != nil || expect == nil {
			return fmt.Errorf("process[%d]: expect must be an object", i)
		}
		for _, key := range []string{"exit", "mainEntered", "bound", "refusal"} {
			if _, ok := expect[key]; !ok {
				return fmt.Errorf("process[%d]: expect missing required field %q", i, key)
			}
		}
	}
	return nil
}

func requireRegistrationKeys(raw json.RawMessage) error {
	var regs []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &regs); err != nil {
		return errors.New("registrations must be an array of objects")
	}
	for j, reg := range regs {
		for _, key := range []string{"interface", "provided", "version"} {
			if _, ok := reg[key]; !ok {
				return fmt.Errorf("registrations[%d]: missing required field %q", j, key)
			}
		}
	}
	return nil
}

func isNull(v json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(v), []byte("null"))
}

// ValidateStartupSuite enforces the startup.json schema (startup-v2.md §12).
func ValidateStartupSuite(s *StartupSuite) error {
	if s.Format != startupFormat {
		return fmt.Errorf("unsupported startup vector format %q (expected %q)", s.Format, startupFormat)
	}
	if s.WireVersion != 2 {
		return fmt.Errorf("unsupported wireVersion %d (expected 2)", s.WireVersion)
	}
	if len(s.Casing) == 0 || len(s.Resolve) == 0 || len(s.Process) == 0 || len(s.Sequence) == 0 {
		return errors.New("startup vectors need casing, resolve, process and sequence cases")
	}
	if s.Pair != nil && len(s.Pair) == 0 {
		return errors.New(`startup vectors: a "pair" section, when given, has cases`)
	}
	for i, c := range s.Casing {
		if !startupInterfaceRE.MatchString(c.Interface) || !startupSuffixRE.MatchString(c.Suffix) {
			return fmt.Errorf("casing[%d]: invalid interface %q or suffix %q", i, c.Interface, c.Suffix)
		}
	}
	ids := map[string]bool{}
	claim := func(id string) error {
		if strings.TrimSpace(id) == "" {
			return errors.New("case with empty id")
		}
		if ids[id] {
			return fmt.Errorf("duplicate case id %q", id)
		}
		ids[id] = true
		return nil
	}
	for _, rc := range s.Resolve {
		if err := claim(rc.ID); err != nil {
			return err
		}
		if err := validateResolveCase(rc); err != nil {
			return fmt.Errorf("resolve %q: %w", rc.ID, err)
		}
	}
	for _, pc := range s.Process {
		if err := claim(pc.ID); err != nil {
			return err
		}
		if err := validateProcessCase(pc); err != nil {
			return fmt.Errorf("process %q: %w", pc.ID, err)
		}
	}
	for _, sc := range s.Sequence {
		if err := claim(sc.ID); err != nil {
			return err
		}
		if err := validateSequenceCase(sc); err != nil {
			return fmt.Errorf("sequence %q: %w", sc.ID, err)
		}
	}
	for _, pc := range s.Pair {
		if err := claim(pc.ID); err != nil {
			return err
		}
		if err := validatePairCase(pc); err != nil {
			return fmt.Errorf("pair %q: %w", pc.ID, err)
		}
	}
	return nil
}

func validateSettings(settings map[string]string) error {
	if settings == nil {
		return errors.New("settings is required")
	}
	for name := range settings {
		if !startupSettingRE.MatchString(name) {
			return fmt.Errorf("invalid setting name %q", name)
		}
	}
	return nil
}

func validateRefusal(code string, names []string) error {
	if !startupRefusalCodes[code] {
		return fmt.Errorf("unknown refusal code %q", code)
	}
	if len(names) == 0 {
		return errors.New("a refusal names what it concerns")
	}
	if !sort.StringsAreSorted(names) {
		return fmt.Errorf("refusal names must be sorted: %v", names)
	}
	for i := 1; i < len(names); i++ {
		if names[i] == names[i-1] {
			return fmt.Errorf("refusal names repeat %q", names[i])
		}
	}
	return nil
}

func validateRuntime(runtime string) error {
	if runtime != "process" && runtime != "function" {
		return fmt.Errorf("unknown runtime %q", runtime)
	}
	return nil
}

func validatePhase(phase string) error {
	if phase != "client" && phase != "serve" {
		return fmt.Errorf("unknown phase %q", phase)
	}
	return nil
}

// validateRegistrations checks each registration and adds its interface to
// known. A repeated interface is allowed: it stands for two distinct wagons
// with one name, which a resolver refuses as setting-collision.
func validateRegistrations(regs []Registration, known map[string]bool) error {
	for _, reg := range regs {
		if !startupInterfaceRE.MatchString(reg.Interface) {
			return fmt.Errorf("invalid registration interface %q", reg.Interface)
		}
		known[reg.Interface] = true
		if reg.Provided == nil {
			return fmt.Errorf("registration %q needs provided", reg.Interface)
		}
		if !isNull(reg.Version) {
			var v string
			if err := json.Unmarshal(reg.Version, &v); err != nil {
				return fmt.Errorf("registration %q: version must be null or M.n.p", reg.Interface)
			}
			// The interface version grammar and bound of the wire (interface.md §8).
			if _, err := description.ParseVersion(v); err != nil {
				return fmt.Errorf("registration %q: version must be null or M.n.p: %v", reg.Interface, err)
			}
		}
	}
	return nil
}

func validateExplicit(ex *Explicit, phase string, known map[string]bool) error {
	if ex == nil {
		return nil
	}
	for name, c := range ex.Clients {
		if !known[name] {
			return fmt.Errorf("explicit client %q is not a registration", name)
		}
		if c.TimeoutMS != nil && *c.TimeoutMS < 1 {
			return fmt.Errorf("explicit client %q: timeout_ms must be positive", name)
		}
		if c.URL != nil && *c.URL == "" {
			return fmt.Errorf("explicit client %q: url must not be empty", name)
		}
	}
	if ex.Serve != nil && ex.Mount != nil {
		return errors.New("explicit serve and mount are exclusive")
	}
	if (ex.Serve != nil || ex.Mount != nil) && phase != "serve" {
		return errors.New("explicit serve or mount needs phase serve")
	}
	var ifaces []string
	if ex.Serve != nil {
		ifaces = ex.Serve.Interfaces
		if ex.Serve.Port != nil && (*ex.Serve.Port < 1 || *ex.Serve.Port > 65535) {
			return errors.New("explicit serve port out of range")
		}
		if ex.Serve.Host != nil && *ex.Serve.Host == "" {
			return errors.New("explicit serve host must not be empty")
		}
		if ex.Serve.MaxBodyBytes != nil && *ex.Serve.MaxBodyBytes < 1 {
			return errors.New("explicit serve maxBodyBytes must be positive")
		}
	}
	if ex.Mount != nil {
		ifaces = ex.Mount.Interfaces
	}
	for _, name := range ifaces {
		if !startupInterfaceRE.MatchString(name) {
			return fmt.Errorf("invalid explicit interface %q", name)
		}
	}
	return nil
}

func validateExpect(expect ResolveExpect) error {
	switch expect.Outcome {
	case "snapshot":
		if len(expect.Snapshot) == 0 {
			return errors.New("snapshot outcome needs a non-empty snapshot")
		}
		if expect.Code != "" || expect.Names != nil {
			return errors.New("snapshot outcome takes no code or names")
		}
		return validateSnapshot(expect.Snapshot)
	case "refusal":
		if expect.Snapshot != nil {
			return errors.New("refusal outcome takes no snapshot")
		}
		return validateRefusal(expect.Code, expect.Names)
	default:
		return fmt.Errorf("unknown outcome %q", expect.Outcome)
	}
}

func validateResolveCase(rc ResolveCase) error {
	if strings.TrimSpace(rc.Description) == "" {
		return errors.New("description is required")
	}
	if err := validateRuntime(rc.Runtime); err != nil {
		return err
	}
	if err := validatePhase(rc.Phase); err != nil {
		return err
	}
	if rc.Serving != nil {
		if rc.Phase != "client" {
			return errors.New("serving belongs to phase client")
		}
		for _, name := range rc.Serving {
			if !startupInterfaceRE.MatchString(name) {
				return fmt.Errorf("invalid serving interface %q", name)
			}
		}
	}
	if err := validateSettings(rc.Settings); err != nil {
		return err
	}
	if rc.Registrations == nil {
		return errors.New("registrations is required")
	}
	known := map[string]bool{}
	if err := validateRegistrations(rc.Registrations, known); err != nil {
		return err
	}
	if err := validateExplicit(rc.Explicit, rc.Phase, known); err != nil {
		return err
	}
	return validateExpect(rc.Expect)
}

func validateSequenceCase(sc SequenceCase) error {
	if strings.TrimSpace(sc.Description) == "" {
		return errors.New("description is required")
	}
	if err := validateRuntime(sc.Runtime); err != nil {
		return err
	}
	if err := validateSettings(sc.Settings); err != nil {
		return err
	}
	if sc.Registrations == nil {
		return errors.New("registrations is required")
	}
	known := map[string]bool{}
	if err := validateRegistrations(sc.Registrations, known); err != nil {
		return err
	}
	if len(sc.Steps) == 0 || sc.Steps[0].Resolve == nil {
		return errors.New("the first step resolves: the settings are read there")
	}
	serves := false
	for i, st := range sc.Steps {
		actions := 0
		for _, set := range []bool{st.Environment != nil, st.Register != nil, st.Resolve != nil} {
			if set {
				actions++
			}
		}
		if actions != 1 {
			return fmt.Errorf("steps[%d]: a step has exactly one of environment, register and resolve", i)
		}
		switch {
		case st.Environment != nil:
			for name := range st.Environment {
				if !startupSettingRE.MatchString(name) {
					return fmt.Errorf("steps[%d]: invalid setting name %q", i, name)
				}
			}
		case st.Register != nil:
			if len(st.Register) == 0 {
				return fmt.Errorf("steps[%d]: register names at least one registration", i)
			}
			if err := validateRegistrations(st.Register, known); err != nil {
				return fmt.Errorf("steps[%d]: %w", i, err)
			}
		default:
			r := st.Resolve
			if err := validatePhase(r.Phase); err != nil {
				return fmt.Errorf("steps[%d]: %w", i, err)
			}
			serves = serves || r.Phase == "serve"
			if err := validateExplicit(r.Explicit, r.Phase, known); err != nil {
				return fmt.Errorf("steps[%d]: %w", i, err)
			}
			if err := validateExpect(r.Expect); err != nil {
				return fmt.Errorf("steps[%d]: %w", i, err)
			}
		}
	}
	if !serves {
		return errors.New("a sequence ends in a serve-phase resolve")
	}
	return nil
}

// ---------------------------------------------------------------------------
// Snapshot shapes (startup-v2.md §4.4): every key given is checked strictly.
// ---------------------------------------------------------------------------

var (
	startupRoleKinds    = map[string]bool{"none": true, "serve": true, "main+serve": true}
	startupBindFrom     = map[string]bool{"PORT": true, "CARAVAN_RPC_BIND_ADDR": true, "default": true, "explicit": true}
	startupAuthModes    = map[string]bool{"bearer": true, "none": true, "provider": true}
	startupAuthFrom     = map[string]bool{"CARAVAN_RPC_AUTH": true, "default": true}
	startupBodyFrom     = map[string]bool{"CARAVAN_RPC_MAX_BODY_BYTES": true, "default": true, "explicit": true}
	startupLocalReasons = map[string]bool{"self": true, "inproc": true, "unset": true}
)

// strictObject decodes raw as an object holding every required key and no key
// outside required and optional.
func strictObject(raw json.RawMessage, required, optional []string) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, errors.New("must be an object")
	}
	allowed := map[string]bool{}
	for _, k := range required {
		allowed[k] = true
		if _, ok := obj[k]; !ok {
			return nil, fmt.Errorf("missing key %q", k)
		}
	}
	for _, k := range optional {
		allowed[k] = true
	}
	for k := range obj {
		if !allowed[k] {
			return nil, fmt.Errorf("unknown key %q", k)
		}
	}
	return obj, nil
}

// jsonString decodes raw only when it is a JSON string: Go's Unmarshal of null
// into a string succeeds and leaves the zero value, which must never pass for
// a string.
func jsonString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var v string
	if json.Unmarshal(trimmed, &v) != nil {
		return "", false
	}
	return v, true
}

func jsonStringIn(raw json.RawMessage, set map[string]bool) bool {
	v, ok := jsonString(raw)
	return ok && set[v]
}

func jsonStringMatches(raw json.RawMessage, re *regexp.Regexp) bool {
	v, ok := jsonString(raw)
	return ok && re.MatchString(v)
}

func jsonNonEmptyString(raw json.RawMessage) bool {
	v, ok := jsonString(raw)
	return ok && v != ""
}

// jsonPositiveNumber is true for a JSON number above zero (an integer when
// integer is set); null, which Unmarshal would read as 0, is not a number.
func jsonPositiveNumber(raw json.RawMessage, integer bool) bool {
	var v float64
	if isNull(raw) || json.Unmarshal(raw, &v) != nil || v <= 0 {
		return false
	}
	return !integer || v == float64(int64(v))
}

func validateInterfaceList(raw json.RawMessage) error {
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil || names == nil {
		return errors.New("must be an array of interface names")
	}
	for _, n := range names {
		if !startupInterfaceRE.MatchString(n) {
			return fmt.Errorf("invalid interface %q", n)
		}
	}
	return nil
}

func validateSnapshot(snap map[string]json.RawMessage) error {
	for key, raw := range snap {
		if !startupSnapshotKeys[key] {
			return fmt.Errorf("unknown snapshot key %q", key)
		}
		if err := validateSnapshotKey(key, raw); err != nil {
			return fmt.Errorf("snapshot.%s: %w", key, err)
		}
	}
	return nil
}

func validateSnapshotKey(key string, raw json.RawMessage) error {
	switch key {
	case "role":
		obj, err := strictObject(raw, []string{"kind", "interfaces"}, nil)
		if err != nil {
			return err
		}
		if !jsonStringIn(obj["kind"], startupRoleKinds) {
			return fmt.Errorf("unknown kind %s", obj["kind"])
		}
		return validateInterfaceList(obj["interfaces"])
	case "served":
		return validateInterfaceList(raw)
	case "bind":
		if isNull(raw) {
			return nil
		}
		obj, err := strictObject(raw, []string{"address", "from"}, nil)
		if err != nil {
			return err
		}
		if !jsonNonEmptyString(obj["address"]) || !jsonStringIn(obj["from"], startupBindFrom) {
			return errors.New("needs an address and a known from")
		}
	case "auth":
		if isNull(raw) {
			return nil
		}
		obj, err := strictObject(raw, []string{"mode", "from", "served"}, nil)
		if err != nil {
			return err
		}
		if !jsonStringIn(obj["mode"], startupAuthModes) || !jsonStringIn(obj["from"], startupAuthFrom) {
			return errors.New("unknown mode or from")
		}
		var served map[string]json.RawMessage
		if err := json.Unmarshal(obj["served"], &served); err != nil || served == nil {
			return errors.New("served must be an object")
		}
		for name, tok := range served {
			if !startupInterfaceRE.MatchString(name) {
				return fmt.Errorf("served: invalid interface %q", name)
			}
			t, err := strictObject(tok, []string{"from"}, nil)
			if err != nil {
				return fmt.Errorf("served.%s: %w", name, err)
			}
			if !jsonStringMatches(t["from"], startupSettingRE) {
				return fmt.Errorf("served.%s: from must be a setting name", name)
			}
		}
	case "maxBodyBytes":
		if isNull(raw) {
			return nil
		}
		obj, err := strictObject(raw, []string{"value", "from"}, nil)
		if err != nil {
			return err
		}
		if !jsonPositiveNumber(obj["value"], true) || !jsonStringIn(obj["from"], startupBodyFrom) {
			return errors.New("needs a positive integer value and a known from")
		}
	case "callees", "clients":
		var callees map[string]json.RawMessage
		if err := json.Unmarshal(raw, &callees); err != nil || callees == nil {
			return errors.New("must be an object")
		}
		for name, c := range callees {
			if !startupInterfaceRE.MatchString(name) {
				return fmt.Errorf("invalid interface %q", name)
			}
			if err := validateCallee(c); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
	}
	return nil
}

func validateCallee(raw json.RawMessage) error {
	var head struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return errors.New("must be an object")
	}
	switch head.Mode {
	case "local":
		obj, err := strictObject(raw, []string{"mode", "reason"}, nil)
		if err != nil {
			return err
		}
		if !jsonStringIn(obj["reason"], startupLocalReasons) {
			return fmt.Errorf("unknown reason %s", obj["reason"])
		}
		return nil
	case "http", "function":
		required := []string{"mode", "url", "urlFrom", "timeoutMs"}
		if head.Mode == "http" {
			required = append(required, "token")
		}
		obj, err := strictObject(raw, required, nil)
		if err != nil {
			return err
		}
		if !jsonNonEmptyString(obj["url"]) || !jsonNonEmptyString(obj["urlFrom"]) {
			return errors.New("needs url and urlFrom")
		}
		if !jsonPositiveNumber(obj["timeoutMs"], false) {
			return errors.New("timeoutMs must be positive")
		}
		if tok, ok := obj["token"]; ok && !isNull(tok) {
			t, err := strictObject(tok, []string{"from"}, nil)
			if err != nil {
				return fmt.Errorf("token: %w", err)
			}
			if !jsonNonEmptyString(t["from"]) {
				return errors.New("token.from must be a string")
			}
		}
		return nil
	default:
		return fmt.Errorf("unknown mode %q", head.Mode)
	}
}

var (
	startupEntries  = map[string]bool{"run": true, "serve": true, "cli": true}
	startupWaits    = map[string]bool{"listening": true, "main-entered": true, "main-called": true, "call-entered": true}
	startupControls = map[string]bool{"release-ready": true, "release-held": true, "main-return": true, "main-raise": true}
	startupObserves = map[string]bool{"health": true, "rpc": true, "held-call": true}
	startupSignals  = map[string]syscall.Signal{"SIGTERM": syscall.SIGTERM, "SIGINT": syscall.SIGINT}
)

// validatePlaceholders accepts the runner's port placeholders everywhere and
// {impl}, which the fixture fills with its own implementation reference, where
// allowImpl says so (the cli entry's args).
func validatePlaceholders(allowImpl bool, values ...string) error {
	for _, v := range values {
		for _, p := range startupPlaceholder.FindAllString(v, -1) {
			if p == "{impl}" && allowImpl {
				continue
			}
			if p != "{port}" && p != "{port2}" {
				return fmt.Errorf("unknown placeholder %q", p)
			}
		}
	}
	return nil
}

func validateProcessCase(pc ProcessCase) error {
	if strings.TrimSpace(pc.Description) == "" {
		return errors.New("description is required")
	}
	if !startupEntries[pc.Entry] {
		return fmt.Errorf("unknown entry %q", pc.Entry)
	}
	if (pc.Entry == "cli") != (len(pc.Args) > 0) {
		return errors.New("args are given exactly for the cli entry")
	}
	if err := validateSettings(pc.Settings); err != nil {
		return err
	}
	if err := validatePlaceholders(true, pc.Args...); err != nil {
		return err
	}
	values := make([]string, 0, len(pc.Settings))
	for _, v := range pc.Settings {
		values = append(values, v)
	}
	if err := validatePlaceholders(false, values...); err != nil {
		return err
	}
	if pc.Steps == nil {
		return errors.New("steps is required")
	}
	for i, st := range pc.Steps {
		if err := validateStep(st); err != nil {
			return fmt.Errorf("steps[%d]: %w", i, err)
		}
	}
	ex := pc.Expect
	if ex.Exit == nil || *ex.Exit < 0 || *ex.Exit > 255 {
		return errors.New("expect.exit must be 0 to 255")
	}
	if ex.MainEntered == nil {
		return errors.New("expect.mainEntered is required")
	}
	if ex.Bound != nil {
		b := *ex.Bound
		if b != "{port}" && b != "{port2}" && !startupPortRE.MatchString(b) {
			return fmt.Errorf("expect.bound %q is not a port or placeholder", b)
		}
	}
	if ex.Refusal != nil {
		if err := validateRefusal(ex.Refusal.Code, ex.Refusal.Names); err != nil {
			return err
		}
		if *ex.Exit != 2 || ex.Bound != nil || len(pc.Steps) != 0 {
			return errors.New("a refusal exits 2 with no socket and no steps")
		}
	} else if *ex.Exit == 2 {
		return errors.New("exit 2 is a refusal; name it")
	}
	if ex.Bound == nil {
		for _, st := range pc.Steps {
			if st.Observe == "health" || st.Observe == "rpc" || st.Call != "" {
				return errors.New("HTTP steps need a bound port")
			}
		}
	}
	return nil
}

func validateStep(st Step) error {
	actions := 0
	for _, set := range []bool{st.Wait != "", st.Control != "", st.Observe != "", st.Call != "", st.Signal != ""} {
		if set {
			actions++
		}
	}
	if actions != 1 {
		return errors.New("a step has exactly one of wait, control, observe, call and signal")
	}
	if st.Fields != nil && st.Wait == "" {
		return errors.New("fields belong to wait steps")
	}
	if st.Status != 0 && st.Observe == "" {
		return errors.New("status belongs to observe steps")
	}
	if (st.Interface != "" || st.Code != "") && st.Observe != "rpc" {
		return errors.New("interface and code belong to rpc observations")
	}
	if st.Token != nil && st.Observe != "rpc" && st.Call == "" {
		return errors.New("token belongs to rpc observations and calls")
	}
	switch {
	case st.Wait != "":
		if !startupWaits[st.Wait] {
			return fmt.Errorf("unknown event %q", st.Wait)
		}
	case st.Control != "":
		if !startupControls[st.Control] {
			return fmt.Errorf("unknown control %q", st.Control)
		}
	case st.Observe != "":
		if !startupObserves[st.Observe] {
			return fmt.Errorf("unknown observation %q", st.Observe)
		}
		if st.Status < 100 || st.Status > 599 {
			return errors.New("an observation needs an HTTP status")
		}
		if st.Interface != "" && !startupInterfaceRE.MatchString(st.Interface) {
			return fmt.Errorf("invalid interface %q", st.Interface)
		}
	case st.Call != "":
		if st.Call != "held" {
			return fmt.Errorf("unknown call %q", st.Call)
		}
	case st.Signal != "":
		if _, ok := startupSignals[st.Signal]; !ok {
			return fmt.Errorf("unknown signal %q", st.Signal)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Process engine
// ---------------------------------------------------------------------------

// startupMinimalEnv is the only part of the runner's environment a child gets,
// beside the case's own settings.
var startupMinimalEnv = []string{"PATH", "HOME"}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fixtureEvent map[string]json.RawMessage

// decodeFixtureEvent decodes one line a fixture wrote: one JSON object and
// nothing after it, each name once in its object and no broken text (the rules
// of a message), with a non-empty string "event". A
// member written twice would let one reading of the line see another event
// than the other does, so the line is refused before anything reads it.
func decodeFixtureEvent(line string) (fixtureEvent, error) {
	dec := json.NewDecoder(strings.NewReader(line))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errors.New("not one JSON object")
	}
	e := fixtureEvent{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, errors.New("not one JSON object")
		}
		key := tok.(string) // inside an object, Token gives keys as strings
		if _, seen := e[key]; seen {
			return nil, fmt.Errorf("member %q appears twice", key)
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, errors.New("not one JSON object")
		}
		e[key] = v
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, errors.New("not one JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("something follows the JSON object")
	}
	if err := wire.ValidateValueJSON([]byte(line)); err != nil {
		return nil, err
	}
	var name string
	if err := json.Unmarshal(e["event"], &name); err != nil || name == "" {
		return nil, errors.New(`"event" is not a non-empty string`)
	}
	return e, nil
}

func (e fixtureEvent) name() string {
	var n string
	_ = json.Unmarshal(e["event"], &n)
	return n
}

type eventLog struct {
	mu       sync.Mutex
	events   []fixtureEvent
	protoErr error
	changed  chan struct{}
}

func newEventLog() *eventLog { return &eventLog{changed: make(chan struct{})} }

func (l *eventLog) add(e fixtureEvent, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil && l.protoErr == nil {
		l.protoErr = err
	}
	if err == nil {
		l.events = append(l.events, e)
	}
	close(l.changed)
	l.changed = make(chan struct{})
}

func (l *eventLog) snapshot() ([]fixtureEvent, error, chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]fixtureEvent(nil), l.events...), l.protoErr, l.changed
}

func (l *eventLog) count(name string) int {
	events, _, _ := l.snapshot()
	n := 0
	for _, e := range events {
		if e.name() == name {
			n++
		}
	}
	return n
}

// allocatePorts reserves a distinct port for each placeholder (ports.go).
// Call release once the child given them has been stopped.
func allocatePorts(placeholders ...string) (ports map[string]string, release func(), err error) {
	got, release, err := reservePorts(len(placeholders))
	if err != nil {
		return nil, nil, err
	}
	ports = make(map[string]string, len(placeholders))
	for i, ph := range placeholders {
		ports[ph] = strconv.Itoa(got[i])
	}
	return ports, release, nil
}

// listenLoopback listens on a free loopback port, for a listener the runner
// holds itself (the pair relay). Tests replace it with a listener that reuses
// ports as eagerly as an operating system may.
var listenLoopback = func() (net.Listener, error) {
	return net.Listen("tcp", "127.0.0.1:0")
}

// portSubstituter fills every placeholder in ports with its port.
func portSubstituter(ports map[string]string) func(string) string {
	return func(s string) string {
		for ph, p := range ports {
			s = strings.ReplaceAll(s, ph, p)
		}
		return s
	}
}

// childEnv is a child's whole environment: the runner's startupMinimalEnv and
// the given settings, with their placeholders filled.
func childEnv(settings map[string]string, subst func(string) string) []string {
	env := make([]string, 0, len(settings)+len(startupMinimalEnv))
	for _, name := range startupMinimalEnv {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	for name, value := range settings {
		env = append(env, name+"="+subst(value))
	}
	return env
}

// startupChild is a child the runner started and owns until stop.
type startupChild struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser // nil unless the child was started with a stdin pipe
	stderr *lockedBuffer
	exited chan struct{}
	// Valid once exited is closed: the exit status (128+n for a child killed
	// by signal n, -1 when it could not be waited for), and the error that
	// ended the read of its stdout, if any.
	exitCode  int
	stdoutErr error
}

// startChild starts argv with exactly env, in its own process group. Each line
// the child writes to stdout is handed to onLine, in order; exited closes only
// once the child has exited and every line has been handed over. Without
// withStdin, the child's stdin is the null device.
func startChild(argv []string, env []string, wait time.Duration, withStdin bool, onLine func(string)) (*startupChild, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = env
	// The child leads its own process group, so cleanup reaches anything it
	// started; WaitDelay bounds Wait when a grandchild still holds its pipes.
	startInOwnGroup(cmd)
	cmd.WaitDelay = wait / 4
	c := &startupChild{cmd: cmd, stderr: &lockedBuffer{}, exited: make(chan struct{})}
	if withStdin {
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		c.stdin = stdin
	}
	// The child's stdout is copied through a pipe the runner owns, so Wait
	// returns only after every byte the child wrote has been copied.
	stdout, stdoutWriter := io.Pipe()
	cmd.Stdout = stdoutWriter
	cmd.Stderr = c.stderr
	if err := cmd.Start(); err != nil {
		_ = stdoutWriter.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start %q: %w", strings.Join(argv, " "), err)
	}
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer func() { _, _ = io.Copy(io.Discard, stdout) }()
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			onLine(sc.Text())
		}
		c.stdoutErr = sc.Err()
	}()
	go func() {
		werr := cmd.Wait()
		if errors.Is(werr, exec.ErrWaitDelay) {
			// The child exited; only its inherited pipes outlived it.
			werr = nil
			if cmd.ProcessState != nil && !cmd.ProcessState.Success() {
				werr = &exec.ExitError{ProcessState: cmd.ProcessState}
			}
		}
		c.exitCode = 0
		if werr != nil {
			var ee *exec.ExitError
			if errors.As(werr, &ee) {
				c.exitCode = ee.ExitCode()
				if status, ok := ee.Sys().(syscall.WaitStatus); ok && status.Signaled() {
					c.exitCode = 128 + int(status.Signal())
				}
			} else {
				c.exitCode = -1
			}
		}
		_ = stdoutWriter.Close()
		<-readerDone
		close(c.exited)
	}()
	return c, nil
}

// status names how the child exited; valid once exited is closed.
func (c *startupChild) status() string { return fmt.Sprintf("status %d", c.exitCode) }

// stop closes the child's stdin, kills its group unless it has exited, waits
// for it, and kills the group once more for anything the child left running.
func (c *startupChild) stop() {
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	select {
	case <-c.exited:
	default:
		killGroup(c.cmd)
		<-c.exited
	}
	killGroup(c.cmd)
}

type heldResult struct {
	answer httpAnswer
	err    error
}

type processRun struct {
	*startupChild
	pc        ProcessCase
	wait      time.Duration
	events    *eventLog
	baseURL   string
	held      chan heldResult
	bodies401 []string
	httpc     *http.Client

	// identity is the described provider's "Conformance@<M.n.p>", or empty
	// for the bare run.
	identity string
}

// interfaceHeader is the X-Caravan-Rpc-Interface value of a request for iface:
// the described identity for Conformance, the bare name otherwise. The URL
// path always keeps the bare name. This is the only place the choice is made.
func (r *processRun) interfaceHeader(iface string) string {
	if r.identity != "" && iface == "Conformance" {
		return r.identity
	}
	return iface
}

// runStartupProcessCases runs every process case against cmdStr and reports
// each one. A described provider's identity, when not empty, is sent for
// Conformance and named in each result line. It returns an error naming the
// cases that failed.
func runStartupProcessCases(suite *StartupSuite, cmdStr string, wait time.Duration, identity string) error {
	cmd := strings.Fields(cmdStr)
	if len(cmd) == 0 {
		return errors.New("empty --startup-cmd")
	}
	tag := ""
	if identity != "" {
		tag = ", described " + identity
	}
	var failed []string
	for _, pc := range suite.Process {
		if err := runProcessCaseAs(cmd, pc, wait, identity); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [startup %s%s]: %v\n", pc.ID, tag, err)
			failed = append(failed, pc.ID)
		} else {
			fmt.Printf("PASS [startup %s%s]\n", pc.ID, tag)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d start-up process case(s) failed: %s", len(failed), strings.Join(failed, ", "))
	}
	return nil
}

// runProcessCaseAs runs one case, sending identity for Conformance when it is
// not empty.
func runProcessCaseAs(cmd []string, pc ProcessCase, wait time.Duration, identity string) (err error) {
	ports, release, err := allocatePorts("{port}", "{port2}")
	if err != nil {
		return err
	}
	// Deferred first, so it runs after the child has been stopped.
	defer release()
	subst := portSubstituter(ports)
	env := childEnv(pc.Settings, subst)

	// A case that holds the default port (below), or expects its child to
	// bind it, first reserves it against other runners for its whole length
	// (ports.go); deferred here, it runs after the child has been stopped.
	defaultPort := strconv.Itoa(portDefault)
	if pc.Expect.Bound == nil || *pc.Expect.Bound == defaultPort {
		releaseDefault, rerr := reserveDefaultPort(time.Now().Add(wait))
		if rerr != nil {
			return rerr
		}
		defer releaseDefault()
	}

	// A case that expects no socket holds the ports the child could bind, so
	// a bind attempt would fail visibly instead of going unseen.
	if pc.Expect.Bound == nil {
		for _, p := range []string{ports["{port}"], ports["{port2}"], defaultPort} {
			if ln, lerr := net.Listen("tcp", "0.0.0.0:"+p); lerr == nil {
				defer ln.Close()
			}
		}
	}

	argv := append([]string{}, cmd...)
	argv = append(argv, "--entry", pc.Entry)
	for _, a := range pc.Args {
		argv = append(argv, subst(a))
	}
	events := newEventLog()
	// The port of the listening event, decoded from the line as written.
	var listened struct {
		sync.Mutex
		seen bool
		port int
	}
	child, err := startChild(argv, env, wait, true, func(raw string) {
		line := strings.TrimSpace(raw)
		if line == "" {
			return
		}
		e, derr := decodeFixtureEvent(line)
		if derr != nil {
			events.add(nil, fmt.Errorf("fixture wrote a line that is not an event, %q: %w", line, derr))
			return
		}
		if e.name() == "listening" {
			// Every listening event is the strict announcement
			// (listening.go), and a fixture makes one only.
			listened.Lock()
			again := listened.seen
			listened.seen = true
			port, lerr := decodeListening(line)
			if !again && lerr == nil {
				listened.port = port
			}
			listened.Unlock()
			switch {
			case again:
				events.add(nil, fmt.Errorf("fixture announced listening a second time: %s", line))
				return
			case lerr != nil:
				events.add(nil, fmt.Errorf("listening event %s: %w", line, lerr))
				return
			}
		}
		events.add(e, nil)
	})
	if err != nil {
		return err
	}
	r := &processRun{
		startupChild: child,
		pc:           pc,
		identity:     identity,
		wait:         wait,
		events:       events,
		held:         make(chan heldResult, 4),
		httpc: &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	defer func() {
		r.stop()
		if err != nil {
			err = fmt.Errorf("%w\nchild stderr:\n%s", err, r.stderr.String())
		}
	}()

	if pc.Expect.Bound != nil {
		if _, werr := r.waitEvent("listening", nil, 0); werr != nil {
			return werr
		}
		want := subst(*pc.Expect.Bound)
		// The same strict announcement every server the runner starts makes
		// (listening.go), checked on the line the fixture wrote.
		listened.Lock()
		got := listened.port
		listened.Unlock()
		if strconv.Itoa(got) != want {
			return fmt.Errorf("bound port: expected %s, fixture reported %d", want, got)
		}
		r.baseURL = "http://127.0.0.1:" + want
	}

	for i, st := range pc.Steps {
		if serr := r.step(st); serr != nil {
			return fmt.Errorf("steps[%d]: %w", i, serr)
		}
	}

	select {
	case <-r.exited:
	case <-time.After(wait):
		return fmt.Errorf("child did not exit within %s", wait)
	}
	return r.verifyEnd(subst)
}

func (r *processRun) verifyEnd(subst func(string) string) error {
	ex := r.pc.Expect
	if r.exitCode != *ex.Exit {
		return fmt.Errorf("exit status: expected %d, got %d", *ex.Exit, r.exitCode)
	}
	events, protoErr, _ := r.events.snapshot()
	if protoErr != nil {
		return protoErr
	}
	mainEntered := false
	listening := false
	for _, e := range events {
		switch e.name() {
		case "main-entered":
			mainEntered = true
		case "listening":
			listening = true
		}
	}
	if mainEntered != *ex.MainEntered {
		return fmt.Errorf("main entered: expected %v, got %v", *ex.MainEntered, mainEntered)
	}
	if ex.Bound == nil && listening {
		return errors.New("expected no socket, but the fixture reported listening")
	}
	var refusals []string
	for _, line := range strings.Split(r.stderr.String(), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "caravan-rpc: refused:") {
			refusals = append(refusals, line)
		}
	}
	if ex.Refusal != nil {
		want := fmt.Sprintf("caravan-rpc: refused: %s: %s", ex.Refusal.Code, strings.Join(ex.Refusal.Names, ","))
		if len(refusals) != 1 || refusals[0] != want {
			return fmt.Errorf("refusal line: expected exactly %q, got %q", want, refusals)
		}
	} else if len(refusals) != 0 {
		return fmt.Errorf("unexpected refusal: %q", refusals)
	}
	for _, b := range r.bodies401 {
		if b != r.bodies401[0] {
			return fmt.Errorf("401 bodies differ:\n%s\n%s", r.bodies401[0], b)
		}
	}
	return nil
}

// waitEvent waits until the fixture has written more than `after` events named
// `name` whose fields match, or the deadline passes, or the child exits.
func (r *processRun) waitEvent(name string, fields map[string]json.RawMessage, after int) (fixtureEvent, error) {
	deadline := time.After(r.wait)
	exitSeen := false
	for {
		events, protoErr, changed := r.events.snapshot()
		if protoErr != nil {
			return nil, protoErr
		}
		seen := 0
		for _, e := range events {
			if e.name() != name {
				continue
			}
			seen++
			if seen <= after {
				continue
			}
			ok := true
			for k, want := range fields {
				if !jsonEqual(want, e[k]) {
					ok = false
				}
			}
			if !ok {
				return nil, fmt.Errorf("event %q: fields %v do not match %v", name, fields, e)
			}
			return e, nil
		}
		select {
		case <-changed:
		case <-r.exited:
			// Every event the child wrote is logged once it has exited: look once more.
			if !exitSeen {
				exitSeen = true
				continue
			}
			return nil, fmt.Errorf("child exited (status %d) before event %q", r.exitCode, name)
		case <-deadline:
			return nil, fmt.Errorf("no %q event within %s", name, r.wait)
		}
	}
}

func (r *processRun) step(st Step) error {
	switch {
	case st.Wait != "":
		_, err := r.waitEvent(st.Wait, st.Fields, 0)
		return err
	case st.Control != "":
		_, err := io.WriteString(r.stdin, st.Control+"\n")
		return err
	case st.Signal != "":
		return r.cmd.Process.Signal(startupSignals[st.Signal])
	case st.Call != "":
		before := r.events.count("call-entered")
		token := st.Token
		go func() {
			client := &http.Client{Timeout: 3 * r.wait, CheckRedirect: r.httpc.CheckRedirect}
			answer, err := r.rpc(client, "Conformance", "async_echo", `{"args":{"text":"held"}}`, token)
			r.held <- heldResult{answer: answer, err: err}
		}()
		_, err := r.waitEvent("call-entered", nil, before)
		return err
	}
	switch st.Observe {
	case "health", "rpc":
		// Controls and signals act asynchronously in the child, so an
		// observation polls until it sees the expected status or the deadline.
		deadline := time.Now().Add(r.wait)
		for {
			answer, err := r.observeOnce(st)
			// An answer of another status than the expected one is still an
			// answer of the server under test: a broken one ends the case.
			if err == nil {
				if cerr := r.checkAnswer(st, answer); cerr != nil {
					return fmt.Errorf("%s: %w", st.Observe, cerr)
				}
				if answer.status == st.Status {
					return nil
				}
			}
			if time.Now().After(deadline) {
				if err != nil {
					return err
				}
				return fmt.Errorf("%s: expected %d, last got %d (%s)", st.Observe, st.Status, answer.status, answer.body)
			}
			select {
			case <-r.exited:
				if err != nil {
					return err
				}
				return fmt.Errorf("%s: child exited; last got %d (%s)", st.Observe, answer.status, answer.body)
			case <-time.After(20 * time.Millisecond):
			}
		}
	case "held-call":
		select {
		case res := <-r.held:
			if res.err != nil {
				return fmt.Errorf("held call: %w", res.err)
			}
			if err := r.checkAnswer(st, res.answer); err != nil {
				return fmt.Errorf("held call: %w", err)
			}
			if res.answer.status != st.Status {
				return fmt.Errorf("held call: expected %d, got %d (%s)", st.Status, res.answer.status, res.answer.body)
			}
			return nil
		case <-time.After(r.wait):
			return fmt.Errorf("held call did not complete within %s", r.wait)
		}
	}
	return fmt.Errorf("unhandled step %+v", st)
}

func (r *processRun) rpc(client *http.Client, iface, method, body string, token *string) (httpAnswer, error) {
	req, err := http.NewRequest(http.MethodPost, r.baseURL+"/_caravan/rpc/"+iface+"/"+method, strings.NewReader(body))
	if err != nil {
		return httpAnswer{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Caravan-Rpc-Version", "2")
	req.Header.Set("X-Caravan-Rpc-Interface", r.interfaceHeader(iface))
	if token != nil {
		req.Header.Set("Authorization", "Bearer "+*token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return httpAnswer{}, fmt.Errorf("rpc %s/%s: %w", iface, method, err)
	}
	defer resp.Body.Close()
	return readAnswer(resp), nil
}

func (r *processRun) observeOnce(st Step) (httpAnswer, error) {
	if st.Observe == "health" {
		ctx, cancel := context.WithTimeout(context.Background(), r.httpc.Timeout)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, r.baseURL+"/_caravan/health", nil)
		resp, err := r.httpc.Do(req)
		if err != nil {
			return httpAnswer{}, fmt.Errorf("health: %w", err)
		}
		defer resp.Body.Close()
		return readAnswer(resp), nil
	}
	iface := st.Interface
	if iface == "" {
		iface = "Conformance"
	}
	return r.rpc(r.httpc, iface, "ping", `{"args":{}}`, st.Token)
}

// checkAnswer checks one answer whole by its own status, whatever status the
// step expects, and what the step says of an answer with the expected one.
func (r *processRun) checkAnswer(st Step, a httpAnswer) error {
	if st.Observe == "health" {
		return a.checkHealth()
	}
	if a.status == http.StatusOK {
		result, err := a.checkSuccess()
		if err == nil && st.Observe == "held-call" && !jsonEqual(result, json.RawMessage(`"held"`)) {
			return a.fault(errors.New(`the result must be "held"`))
		}
		return err
	}
	code, err := a.checkError()
	if err != nil {
		return err
	}
	if a.status == http.StatusUnauthorized {
		r.bodies401 = append(r.bodies401, string(a.body))
	}
	if st.Code != "" && a.status == st.Status && code != st.Code {
		return a.fault(fmt.Errorf("expected the code %q", st.Code))
	}
	return nil
}

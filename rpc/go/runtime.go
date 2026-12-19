package caravanrpc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"math"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/paulxiep/caravan/conformance/wire"
	"github.com/paulxiep/caravan/conformance/wire/description"
	"github.com/paulxiep/caravan/rpc/go/generated"
)

// RuntimeOption configures an isolated Runtime created by NewRuntime.
type RuntimeOption func(*Runtime)

// WithSettings configures an explicit static settings map for the Runtime.
func WithSettings(env map[string]string) RuntimeOption {
	cloned := maps.Clone(env)
	return func(rt *Runtime) {
		rt.settingsFunc = func() map[string]string {
			return maps.Clone(cloned)
		}
	}
}

// WithSettingsFunc configures a callback invoked once to read settings for the Runtime.
func WithSettingsFunc(fn func() map[string]string) RuntimeOption {
	return func(rt *Runtime) {
		if fn != nil {
			rt.settingsFunc = fn
		}
	}
}

// WithRuntimeErrorLog configures the logger used for internal server/provider errors.
func WithRuntimeErrorLog(l *log.Logger) RuntimeOption {
	return func(rt *Runtime) {
		rt.errorLog = l
	}
}

// WithStderr configures the writer receiving start-up refusal lines and main failure logs.
func WithStderr(w io.Writer) RuntimeOption {
	return func(rt *Runtime) {
		if w != nil {
			rt.stderr = w
		}
	}
}

// WithExitFunc configures the process exit function invoked by Serve and Run.
func WithExitFunc(fn func(int)) RuntimeOption {
	return func(rt *Runtime) {
		if fn != nil {
			rt.exitFunc = fn
		}
	}
}

type descPtrKey struct {
	typ reflect.Type
	ptr uintptr
}

func pointerKeyOf(v any) (descPtrKey, bool) {
	if v == nil {
		return descPtrKey{}, false
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer && !rv.IsNil() {
		return descPtrKey{typ: rv.Type(), ptr: rv.Pointer()}, true
	}
	return descPtrKey{}, false
}

type regEntry struct {
	name       string
	version    string
	desc       any
	provided   bool
	provider   any
	rawSpec    wire.InterfaceSpec
	hasRawSpec bool
	spec       wire.InterfaceSpec
}

// Runtime holds process settings (read once), registered descriptors and
// providers, and the active serving ownership set per wire/startup-v2.md §4–§8.
type Runtime struct {
	mu             sync.RWMutex
	settingsFunc   func() map[string]string
	settingsLoaded bool
	settings       map[string]string

	usePinned bool
	entries   []*regEntry
	byPtr     map[descPtrKey]*regEntry

	owners         map[string]int
	servingBegan   bool
	servingChanges uint64

	errorLog *log.Logger
	stderr   io.Writer
	exitFunc func(int)
}

// NewRuntime creates an isolated Runtime with its own registry and settings.
// Unlike DefaultRuntime, NewRuntime does not automatically pull global
// generated.PinnedDescriptors().
func NewRuntime(opts ...RuntimeOption) *Runtime {
	rt := &Runtime{
		settingsFunc: readOSEnviron,
		usePinned:    false,
		byPtr:        make(map[descPtrKey]*regEntry),
		owners:       make(map[string]int),
		stderr:       os.Stderr,
		exitFunc:     os.Exit,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(rt)
		}
	}
	return rt
}

var (
	defaultRuntimeOnce sync.Once
	defaultRuntime     *Runtime
)

// DefaultRuntime returns the process-wide default Runtime backed by os.Environ(),
// generated.PinnedDescriptors(), os.Stderr, and os.Exit.
func DefaultRuntime() *Runtime {
	defaultRuntimeOnce.Do(func() {
		defaultRuntime = &Runtime{
			settingsFunc: readOSEnviron,
			usePinned:    true,
			byPtr:        make(map[descPtrKey]*regEntry),
			owners:       make(map[string]int),
			stderr:       os.Stderr,
			exitFunc:     os.Exit,
		}
	})
	return defaultRuntime
}

// readOSEnviron reads os.Environ() preserving raw byte values while skipping
// entries whose key is not valid UTF-8.
func readOSEnviron() map[string]string {
	env := os.Environ()
	out := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !utf8.ValidString(k) {
			continue
		}
		out[k] = v
	}
	return out
}

func (rt *Runtime) syncPinnedLocked() {
	if !rt.usePinned {
		return
	}
	for _, d := range generated.PinnedDescriptors() {
		if isNilValue(d) {
			continue
		}
		rt.registerMetaLocked(d, d.InterfaceName(), d.InterfaceVersion())
	}
}

func (rt *Runtime) registerMetaLocked(desc any, name, version string) *regEntry {
	if key, ok := pointerKeyOf(desc); ok {
		if existing, found := rt.byPtr[key]; found {
			existing.desc = desc
			return existing
		}
		entry := &regEntry{name: name, version: version, desc: desc}
		rt.entries = append(rt.entries, entry)
		rt.byPtr[key] = entry
		return entry
	}
	entry := &regEntry{name: name, version: version, desc: desc}
	rt.entries = append(rt.entries, entry)
	return entry
}

// Register adds an unprovided descriptor to rt by pointer identity. Registering
// two distinct descriptor pointers with the same interface name creates two
// registrations so Resolve Check 2 detects setting-collision.
func (rt *Runtime) Register(desc generated.DescriptorMeta) error {
	if rt == nil {
		return errors.New("caravanrpc: runtime must not be nil")
	}
	if isNilValue(desc) {
		return errors.New("caravanrpc: descriptor must not be nil")
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.syncPinnedLocked()
	rt.registerMetaLocked(desc, desc.InterfaceName(), desc.InterfaceVersion())
	return nil
}

// SnapshotSettings triggers the read-once settings snapshot (if not already
// taken) and returns a copy of the snapshotted settings map.
func (rt *Runtime) SnapshotSettings() map[string]string {
	if rt == nil {
		return nil
	}
	return maps.Clone(rt.snapshotSettingsInternal())
}

func (rt *Runtime) snapshotSettingsInternal() map[string]string {
	rt.mu.RLock()
	if rt.settingsLoaded {
		s := rt.settings
		rt.mu.RUnlock()
		return s
	}
	rt.mu.RUnlock()

	rt.mu.Lock()
	defer rt.mu.Unlock()
	if !rt.settingsLoaded {
		var raw map[string]string
		if rt.settingsFunc != nil {
			raw = rt.settingsFunc()
		}
		if raw == nil {
			rt.settings = map[string]string{}
		} else {
			rt.settings = maps.Clone(raw)
		}
		rt.settingsLoaded = true
	}
	return rt.settings
}

func (rt *Runtime) registrationsSnapshot() []Registration {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.syncPinnedLocked()
	out := make([]Registration, len(rt.entries))
	for i, e := range rt.entries {
		var ver *string
		if e.version != "" {
			v := e.version
			ver = &v
		}
		out[i] = Registration{
			Interface: e.name,
			Provided:  e.provided,
			Version:   ver,
		}
	}
	return out
}

func (rt *Runtime) own(interfaces []string) func() {
	rt.mu.Lock()
	rt.servingBegan = true
	rt.servingChanges++
	for _, name := range interfaces {
		rt.owners[name]++
	}
	rt.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			rt.mu.Lock()
			rt.servingChanges++
			for _, name := range interfaces {
				left := rt.owners[name] - 1
				if left <= 0 {
					delete(rt.owners, name)
				} else {
					rt.owners[name] = left
				}
			}
			rt.mu.Unlock()
		})
	}
}

func (rt *Runtime) servingState() (serving []string, changes uint64) {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	if !rt.servingBegan {
		return nil, rt.servingChanges
	}
	out := make([]string, 0, len(rt.owners))
	for name := range rt.owners {
		out = append(out, name)
	}
	slices.Sort(out)
	return out, rt.servingChanges
}

func (rt *Runtime) currentServingChanges() uint64 {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.servingChanges
}

func (rt *Runtime) currentProvider(ifaceName string) any {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	for _, e := range rt.entries {
		if e.name == ifaceName && e.provided {
			return e.provider
		}
	}
	return nil
}

func (rt *Runtime) findEntry(ifaceName string) *regEntry {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	for _, e := range rt.entries {
		if e.name == ifaceName {
			return e
		}
	}
	return nil
}

func (rt *Runtime) findProvidedEntry(ifaceName string) *regEntry {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	for _, e := range rt.entries {
		if e.name == ifaceName && e.provided {
			return e
		}
	}
	return nil
}

func isInterfaceName(name string) bool {
	if name == "" || name[0] < 'A' || name[0] > 'Z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func isSemverTriple(v string) bool {
	_, err := description.ParseVersion(v)
	return err == nil
}

func isValidSHA256Digest(d string) bool {
	if !strings.HasPrefix(d, "sha256:") || len(d) != len("sha256:")+64 {
		return false
	}
	for i := len("sha256:"); i < len(d); i++ {
		c := d[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func validDescriptorMeta(desc any, expectedName, expectedVersion string) (generated.DescriptorMeta, bool) {
	meta, ok := desc.(generated.DescriptorMeta)
	if !ok || isNilValue(meta) {
		return nil, false
	}
	name := meta.InterfaceName()
	ver := meta.InterfaceVersion()
	if name == "" || name != expectedName || !isInterfaceName(name) {
		return nil, false
	}
	if ver == "" || ver != expectedVersion || !isSemverTriple(ver) {
		return nil, false
	}
	if !isValidSHA256Digest(meta.InterfaceDigest()) {
		return nil, false
	}
	return meta, true
}

func hasClientFactory(desc any) bool {
	cf, ok := desc.(interface{ HasClientFactory() bool })
	return ok && cf.HasClientFactory()
}

func (rt *Runtime) isValidServedEntryLocked(entry *regEntry) bool {
	if entry == nil || !entry.provided || !entry.hasRawSpec {
		return false
	}
	meta, ok := validDescriptorMeta(entry.desc, entry.name, entry.version)
	if !ok || meta.IsCallerOnly() {
		return false
	}
	if entry.rawSpec.Name != entry.name || entry.rawSpec.Version != entry.version {
		return false
	}
	if entry.rawSpec.Methods == nil {
		return false
	}
	for _, fn := range entry.rawSpec.Methods {
		if fn == nil {
			return false
		}
	}
	return true
}

func (rt *Runtime) isValidSplitEntryLocked(entry *regEntry) bool {
	if entry == nil {
		return false
	}
	if _, ok := validDescriptorMeta(entry.desc, entry.name, entry.version); !ok {
		return false
	}
	return hasClientFactory(entry.desc)
}

// validateBootBindings implements Check 14 (type-unsupported) per
// wire/startup-v2.md §4.3 after Checks 1–13 succeed: every served interface
// must bind a consistent provider spec, and every split (non-local)
// callee must bind a valid descriptor with a client factory.
func (rt *Runtime) validateBootBindings(served []string, callees map[string]CalleeSnapshot) *StartupRefusal {
	rt.mu.RLock()
	defer rt.mu.RUnlock()

	var bad []string
	for _, ifaceName := range served {
		var found *regEntry
		for _, e := range rt.entries {
			if e.name == ifaceName && e.provided {
				found = e
				break
			}
		}
		if !rt.isValidServedEntryLocked(found) {
			bad = append(bad, ifaceName)
		}
	}
	for ifaceName, callee := range callees {
		if callee.Mode == "local" {
			continue
		}
		var found *regEntry
		for _, e := range rt.entries {
			if e.name == ifaceName {
				found = e
				break
			}
		}
		if !rt.isValidSplitEntryLocked(found) {
			bad = append(bad, ifaceName)
		}
	}
	if len(bad) > 0 {
		return newRefusal(RefusalTypeUnsupported, bad)
	}
	return nil
}

func (rt *Runtime) lookupMethod(entry *regEntry, methodName string) wire.MethodFunc {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	if entry == nil || !entry.provided {
		return nil
	}
	return entry.spec.Methods[methodName]
}

// Provide registers impl as the provider for w on DefaultRuntime, replacing any
// earlier provider immediately for both local calls and active HTTP servers.
func Provide[P any](w Provider[P], impl P) error {
	return ProvideOn(DefaultRuntime(), w, impl)
}

// ProvideOn registers impl as the provider for w on rt, replacing any earlier
// provider immediately for both local calls and active HTTP servers.
func ProvideOn[P any](rt *Runtime, w Provider[P], impl P) error {
	if rt == nil {
		return errors.New("caravanrpc: runtime must not be nil")
	}
	if isNilValue(w) {
		return errors.New("caravanrpc: provider descriptor must not be nil")
	}
	if isNilValue(impl) {
		return errors.New("caravanrpc: provider implementation must not be nil")
	}
	var (
		rawSpec    wire.InterfaceSpec
		hasRawSpec bool
		spec       wire.InterfaceSpec
	)
	sb, hasSBCheck := any(w).(interface{ HasSpecBuilder() bool })
	if !hasSBCheck || sb.HasSpecBuilder() {
		rawSpec = w.BuildInterfaceSpec(impl)
		hasRawSpec = true
		spec = wrapSpecWithErrorLog(rawSpec, rt.errorLog)
	}

	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.syncPinnedLocked()
	entry := rt.registerMetaLocked(w, w.InterfaceName(), w.InterfaceVersion())
	entry.provided = true
	entry.provider = impl
	entry.rawSpec = rawSpec
	entry.hasRawSpec = hasRawSpec
	entry.spec = spec
	return nil
}

// ClientOption configures a runtime client created by Client or ClientOn.
type ClientOption func(*clientOptions)

type clientOptions struct {
	url        string
	hasURL     bool
	token      string
	hasToken   bool
	timeout    time.Duration
	hasTimeout bool
	httpClient *http.Client
}

// WithClientURL overrides the callee base URL for this client only.
func WithClientURL(baseURL string) ClientOption {
	return func(o *clientOptions) {
		o.url = baseURL
		o.hasURL = true
	}
}

// WithClientToken overrides the bearer token sent by this client only.
// Passing an empty string sends no Authorization header.
func WithClientToken(token string) ClientOption {
	return func(o *clientOptions) {
		o.token = token
		o.hasToken = true
	}
}

// WithClientTimeout overrides the per-call timeout for this client only.
func WithClientTimeout(d time.Duration) ClientOption {
	return func(o *clientOptions) {
		o.timeout = d
		o.hasTimeout = true
	}
}

// WithClientHTTPClient configures the underlying *http.Client used for HTTP calls.
func WithClientHTTPClient(hc *http.Client) ClientOption {
	return func(o *clientOptions) {
		o.httpClient = hc
	}
}

const maxTimeoutMs = int64(math.MaxInt64 / time.Millisecond)

func clampTimeoutDuration(ms int64) time.Duration {
	if ms <= 0 {
		return wire.DefaultClientTimeout
	}
	if ms >= maxTimeoutMs {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(ms) * time.Millisecond
}

// Client constructs a typed runtime client for c on DefaultRuntime.
func Client[C any](c Caller[C], opts ...ClientOption) (C, error) {
	return ClientOn(DefaultRuntime(), c, opts...)
}

// ClientOn constructs a typed runtime client for c on rt.
// It validates options and runs the start-up resolver synchronously, returning
// *StartupRefusal on any start-up refusal.
func ClientOn[C any](rt *Runtime, c Caller[C], opts ...ClientOption) (C, error) {
	var zero C
	if rt == nil {
		return zero, errors.New("caravanrpc: runtime must not be nil")
	}
	if isNilValue(c) {
		return zero, errors.New("caravanrpc: caller descriptor must not be nil")
	}
	var cfg clientOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.hasURL {
		if _, ok := parseBaseAddress(cfg.url); !ok {
			return zero, errors.New("caravanrpc: client URL must be a valid http or https base address")
		}
	}
	if cfg.hasTimeout && cfg.timeout <= 0 {
		return zero, errors.New("caravanrpc: client timeout must be positive")
	}

	var explicitClient ExplicitClient
	if cfg.hasURL {
		u := cfg.url
		explicitClient.URL = &u
	}
	if cfg.hasToken {
		t := cfg.token
		explicitClient.Token = &t
	}
	if cfg.hasTimeout {
		ms := cfg.timeout.Milliseconds()
		if ms <= 0 {
			ms = 1
		}
		explicitClient.TimeoutMs = &ms
	}

	ifaceName := c.InterfaceName()

	// Ensure c is known on rt and capture known registrations at Client build time.
	rt.mu.Lock()
	rt.syncPinnedLocked()
	rt.registerMetaLocked(c, ifaceName, c.InterfaceVersion())
	knownRegs := make([]Registration, len(rt.entries))
	for i, e := range rt.entries {
		var ver *string
		if e.version != "" {
			v := e.version
			ver = &v
		}
		knownRegs[i] = Registration{
			Interface: e.name,
			Provided:  e.provided,
			Version:   ver,
		}
	}
	rt.mu.Unlock()

	var (
		cacheMu        sync.Mutex
		cachedValid    bool
		cachedChanges  uint64
		cachedDispatch generated.Dispatch
	)

	decide := func() generated.Dispatch {
		cacheMu.Lock()
		defer cacheMu.Unlock()

		servingNow, changes := rt.servingState()
		if cachedValid && cachedChanges == changes {
			d := cachedDispatch
			if d.Mode == generated.DispatchLocal {
				d.Provider = rt.currentProvider(ifaceName)
			}
			return d
		}

		settings := rt.snapshotSettingsInternal()
		snap, refusal := Resolve(ResolveInput{
			Settings:      settings,
			Runtime:       "process",
			Phase:         "client",
			Registrations: knownRegs,
			Explicit: &ResolveExplicit{
				Clients: map[string]ExplicitClient{
					ifaceName: explicitClient,
				},
			},
			Serving: servingNow,
		})
		if refusal != nil {
			return generated.Dispatch{Err: refusal}
		}
		callee := snap.Clients[ifaceName]
		if bootRefusal := rt.validateBootBindings(nil, snap.Callees); bootRefusal != nil {
			return generated.Dispatch{Err: bootRefusal}
		}
		if callee.Mode != "local" {
			if _, ok := validDescriptorMeta(c, ifaceName, c.InterfaceVersion()); !ok || !hasClientFactory(c) {
				return generated.Dispatch{Err: newRefusal(RefusalTypeUnsupported, []string{ifaceName})}
			}
		}
		var d generated.Dispatch
		switch callee.Mode {
		case "local":
			d = generated.Dispatch{Mode: generated.DispatchLocal}
		case "function":
			d = generated.Dispatch{Mode: generated.DispatchFunction}
		default:
			tok := ""
			if callee.Token != nil {
				if callee.Token.Kind == "explicit" {
					tok = cfg.token
				} else {
					tok = settings[callee.Token.Name]
				}
			}
			timeout := clampTimeoutDuration(callee.TimeoutMs)
			if cfg.hasTimeout {
				timeout = cfg.timeout
			}
			wc := wire.NewClient(wire.ClientConfig{
				BaseURL:    callee.URL,
				Token:      tok,
				Timeout:    timeout,
				HTTPClient: cfg.httpClient,
			})
			d = generated.Dispatch{
				Mode:       generated.DispatchHTTP,
				WireClient: wc,
				Timeout:    timeout,
			}
		}

		cachedDispatch = d
		cachedChanges = changes
		cachedValid = true

		if d.Mode == generated.DispatchLocal {
			d.Provider = rt.currentProvider(ifaceName)
		}
		return d
	}

	// Run resolution synchronously so start-up refusals return immediately.
	if initial := decide(); initial.Err != nil {
		return zero, initial.Err
	}
	if !hasClientFactory(c) {
		return zero, newRefusal(RefusalTypeUnsupported, []string{ifaceName})
	}

	return c.NewRuntimeClient(decide), nil
}

// buildDynamicSpec constructs a wire.InterfaceSpec whose method handlers read
// the latest registered implementation from rt on every call.
func (rt *Runtime) buildDynamicSpec(entry *regEntry, ifaceToken string) wire.InterfaceSpec {
	rt.mu.RLock()
	baseSpec := entry.spec
	rt.mu.RUnlock()

	methods := make(map[string]wire.MethodFunc, len(baseSpec.Methods))
	for methodName := range baseSpec.Methods {
		mName := methodName
		methods[mName] = func(ctx context.Context, args map[string]json.RawMessage) (any, *wire.ErrorBody, error) {
			fn := rt.lookupMethod(entry, mName)
			if fn == nil {
				return nil, nil, errors.New("caravanrpc: provider method unavailable")
			}
			return fn(ctx, args)
		}
	}
	return wire.InterfaceSpec{
		Name:    baseSpec.Name,
		Version: baseSpec.Version,
		Token:   ifaceToken,
		Methods: methods,
	}
}

package caravanrpc

import (
	"fmt"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/conformance/wire/startup"
)

// RefusalCode is a start-up refusal code defined by wire/startup-v2.md §11.
type RefusalCode string

const (
	RefusalRoleInvalid         RefusalCode = "role-invalid"
	RefusalSettingCollision    RefusalCode = "setting-collision"
	RefusalPeersInvalid        RefusalCode = "peers-invalid"
	RefusalIndirectionUnset    RefusalCode = "indirection-unset"
	RefusalAuthInvalid         RefusalCode = "auth-invalid"
	RefusalAuthProviderOnHTTP  RefusalCode = "auth-provider-on-http"
	RefusalBindInvalid         RefusalCode = "bind-invalid"
	RefusalBindMissing         RefusalCode = "bind-missing"
	RefusalBindConflict        RefusalCode = "bind-conflict"
	RefusalBodyLimitInvalid    RefusalCode = "body-limit-invalid"
	RefusalNoProvider          RefusalCode = "no-provider"
	RefusalTokenMissing        RefusalCode = "token-missing"
	RefusalTokenInvalid        RefusalCode = "token-invalid"
	RefusalTypeUnsupported     RefusalCode = "type-unsupported"
	RefusalDescriptionInvalid  RefusalCode = "description-invalid"
	RefusalDescriptionMismatch RefusalCode = "description-mismatch"
)

// StartupRefusal describes a start-up contract refusal per wire/startup-v2.md §9.3.
type StartupRefusal struct {
	Code  RefusalCode
	Names []string
	Line  string
}

// Error returns the canonical single-line start-up refusal message.
func (e *StartupRefusal) Error() string {
	if e == nil {
		return ""
	}
	return e.Line
}

func newRefusal(code RefusalCode, names []string) *StartupRefusal {
	seen := make(map[string]struct{}, len(names))
	uniq := make([]string, 0, len(names))
	for _, n := range names {
		if _, ok := seen[n]; !ok {
			seen[n] = struct{}{}
			uniq = append(uniq, n)
		}
	}
	slices.Sort(uniq)
	return &StartupRefusal{
		Code:  code,
		Names: uniq,
		Line:  "caravan-rpc: refused: " + string(code) + ": " + strings.Join(uniq, ","),
	}
}

// Registration describes a known wagon in a ResolveInput.
type Registration struct {
	Interface string
	Provided  bool
	Version   *string
}

// ExplicitClient holds per-client explicit arguments for Resolve.
type ExplicitClient struct {
	URL       *string
	Token     *string
	TimeoutMs *int64
}

// ExplicitServe holds explicit standalone serving arguments for Resolve.
type ExplicitServe struct {
	Interfaces   []string
	Port         *int
	Host         *string
	MaxBodyBytes *int64
}

// ExplicitMount holds explicit mounting arguments for Resolve.
type ExplicitMount struct {
	Interfaces []string
}

// ResolveExplicit groups explicit code arguments for Resolve.
type ResolveExplicit struct {
	Clients map[string]ExplicitClient
	Serve   *ExplicitServe
	Mount   *ExplicitMount
}

// ResolveInput is the pure input to Resolve per wire/startup-v2.md §4.
// Serving == nil means serving has not begun; a non-nil empty slice []string{}
// means serving began and all owners have closed.
type ResolveInput struct {
	Settings      map[string]string
	Runtime       string
	Phase         string
	Registrations []Registration
	Explicit      *ResolveExplicit
	Serving       []string
}

// RoleSnapshot records the parsed CARAVAN_RPC_ROLE.
type RoleSnapshot struct {
	Kind       string
	Interfaces []string
}

// BindSnapshot records the resolved standalone listen address and its source.
type BindSnapshot struct {
	Host string
	Port int
	From string
}

// AuthSnapshot records the resolved server authentication mode and per-interface
// bearer token setting names.
type AuthSnapshot struct {
	Mode   string
	From   string
	Served map[string]string
}

// MaxBodyBytesSnapshot records the resolved request body limit and its source.
type MaxBodyBytesSnapshot struct {
	Value int64
	From  string
}

// TokenSource identifies where a caller bearer credential comes from.
// Kind is "explicit" for an explicit token argument or "setting" for a process setting.
type TokenSource struct {
	Kind string
	Name string
}

// CalleeSnapshot records how a caller reaches an interface.
type CalleeSnapshot struct {
	Mode      string
	Reason    string
	URL       string
	URLFrom   string
	Token     *TokenSource
	TimeoutMs int64
}

// Snapshot is the resolved start-up state returned by Resolve.
type Snapshot struct {
	Role         RoleSnapshot
	Served       []string
	Bind         *BindSnapshot
	Auth         *AuthSnapshot
	MaxBodyBytes *MaxBodyBytesSnapshot
	Callees      map[string]CalleeSnapshot
	Clients      map[string]CalleeSnapshot
}

const (
	roleSetting         = "CARAVAN_RPC_ROLE"
	peersSetting        = "CARAVAN_RPC_PEERS"
	peerSettingPrefix   = "CARAVAN_RPC_PEER_"
	tokenSettingPrefix  = "CARAVAN_RPC_TOKEN_"
	sharedSecretSetting = "CARAVAN_RPC_SHARED_SECRET"
	authSetting         = "CARAVAN_RPC_AUTH"
	portSetting         = "PORT"
	bindAddrSetting     = "CARAVAN_RPC_BIND_ADDR"
	maxBodyBytesSetting = "CARAVAN_RPC_MAX_BODY_BYTES"

	defaultHost         = "0.0.0.0"
	defaultPort         = 8080
	defaultMaxBodyBytes = 4 * 1024 * 1024
	defaultTimeoutMs    = 30000

	tokenArgumentName = "token"
)

func readSetting(settings map[string]string, name string) (string, bool) {
	if settings == nil {
		return "", false
	}
	v, ok := settings[name]
	if !ok || v == "" {
		return "", false
	}
	return v, true
}

func isValidCredential(value string) bool {
	if len(value) == 0 {
		return false
	}
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b < 0x21 || b > 0x7E {
			return false
		}
	}
	return true
}

func parseRole(raw string, present bool) (RoleSnapshot, bool) {
	if !present {
		return RoleSnapshot{Kind: "none", Interfaces: []string{}}, true
	}
	type prefixSpec struct {
		prefix string
		kind   string
	}
	prefixes := []prefixSpec{
		{prefix: "main+serve:", kind: "main+serve"},
		{prefix: "serve:", kind: "serve"},
		{prefix: "peer-", kind: "serve"},
	}
	for _, spec := range prefixes {
		if !strings.HasPrefix(raw, spec.prefix) {
			continue
		}
		rest := raw[len(spec.prefix):]
		names := strings.Split(rest, ",")
		if spec.prefix == "peer-" && len(names) != 1 {
			return RoleSnapshot{}, false
		}
		seen := make(map[string]struct{}, len(names))
		for _, n := range names {
			if !reInterfaceName.MatchString(n) {
				return RoleSnapshot{}, false
			}
			if _, dup := seen[n]; dup {
				return RoleSnapshot{}, false
			}
			seen[n] = struct{}{}
		}
		return RoleSnapshot{Kind: spec.kind, Interfaces: names}, true
	}
	return RoleSnapshot{}, false
}

type knownWagon struct {
	name     string
	suffix   string
	provided bool
}

type calleeLookup struct {
	settings map[string]string
	table    map[string]peerEntry
	self     map[string]struct{}
	direct   map[string]string
}

func callerToken(lookup *calleeLookup, w knownWagon) *TokenSource {
	candidates := make([]string, 0, 3)
	candidates = append(candidates, tokenSettingPrefix+w.suffix)
	if entry, ok := lookup.table[w.name]; ok && entry.hasTokenSetting {
		candidates = append(candidates, entry.tokenSetting)
	}
	candidates = append(candidates, sharedSecretSetting)
	for _, setting := range candidates {
		if _, ok := readSetting(lookup.settings, setting); ok {
			return &TokenSource{Kind: "setting", Name: setting}
		}
	}
	return nil
}

func timeoutOf(entry peerEntry, hasEntry bool) int64 {
	if hasEntry && entry.hasTimeoutMs {
		return entry.timeoutMs
	}
	return defaultTimeoutMs
}

func calleeOf(lookup *calleeLookup, w knownWagon) CalleeSnapshot {
	entry, hasEntry := lookup.table[w.name]
	timeoutMs := timeoutOf(entry, hasEntry)
	if _, isSelf := lookup.self[w.name]; isSelf {
		return CalleeSnapshot{Mode: "local", Reason: "self"}
	}
	if directURL, ok := lookup.direct[w.name]; ok {
		return CalleeSnapshot{
			Mode:      "http",
			URL:       directURL,
			URLFrom:   peerSettingPrefix + w.suffix,
			Token:     callerToken(lookup, w),
			TimeoutMs: timeoutMs,
		}
	}
	if !hasEntry {
		return CalleeSnapshot{Mode: "local", Reason: "unset"}
	}
	if entry.mode == "inproc" {
		return CalleeSnapshot{Mode: "local", Reason: "inproc"}
	}
	var url, from string
	if entry.hasURL {
		url = entry.url
		from = peersSetting
	} else {
		v, ok := readSetting(lookup.settings, entry.urlSetting)
		if !ok {
			panic("caravanrpc: table entry without address passed validation")
		}
		url = v
		from = entry.urlSetting
	}
	if entry.mode == "function" {
		return CalleeSnapshot{
			Mode:      "function",
			URL:       url,
			URLFrom:   from,
			TimeoutMs: timeoutMs,
		}
	}
	return CalleeSnapshot{
		Mode:      "http",
		URL:       url,
		URLFrom:   from,
		Token:     callerToken(lookup, w),
		TimeoutMs: timeoutMs,
	}
}

func explicitCallee(lookup *calleeLookup, w knownWagon, base CalleeSnapshot, args ExplicitClient) CalleeSnapshot {
	var expToken *TokenSource
	if args.Token != nil {
		expToken = &TokenSource{Kind: "explicit"}
	}
	if args.URL != nil {
		tok := expToken
		if tok == nil {
			tok = callerToken(lookup, w)
		}
		entry, hasEntry := lookup.table[w.name]
		timeoutMs := timeoutOf(entry, hasEntry)
		if args.TimeoutMs != nil {
			timeoutMs = *args.TimeoutMs
		}
		return CalleeSnapshot{
			Mode:      "http",
			URL:       *args.URL,
			URLFrom:   "explicit",
			Token:     tok,
			TimeoutMs: timeoutMs,
		}
	}
	if base.Mode == "local" {
		return base
	}
	timeoutMs := base.TimeoutMs
	if args.TimeoutMs != nil {
		timeoutMs = *args.TimeoutMs
	}
	if base.Mode == "function" {
		base.TimeoutMs = timeoutMs
		return base
	}
	tok := base.Token
	if expToken != nil {
		tok = expToken
	}
	base.Token = tok
	base.TimeoutMs = timeoutMs
	return base
}

func malformedCredentials(
	settings map[string]string,
	explicit *ResolveExplicit,
	clients map[string]CalleeSnapshot,
	served map[string]string,
) []string {
	var bad []string
	check := func(val string, present bool, name string) {
		if present && val != "" && !isValidCredential(val) {
			bad = append(bad, name)
		}
	}
	for name, callee := range clients {
		if callee.Mode != "http" || callee.Token == nil {
			continue
		}
		if callee.Token.Kind == "explicit" {
			if explicit != nil {
				if ec, ok := explicit.Clients[name]; ok && ec.Token != nil {
					check(*ec.Token, true, tokenArgumentName)
				}
			}
		} else {
			v, ok := readSetting(settings, callee.Token.Name)
			check(v, ok, callee.Token.Name)
		}
	}
	for _, setting := range served {
		v, ok := readSetting(settings, setting)
		check(v, ok, setting)
	}
	return bad
}

func bindOf(settings map[string]string, role RoleSnapshot, serve *ExplicitServe, explicitServe bool) (*BindSnapshot, *StartupRefusal) {
	portRaw, hasPortRaw := readSetting(settings, portSetting)
	addrRaw, hasAddrRaw := readSetting(settings, bindAddrSetting)

	var parsedPort int
	var hasPort bool
	if hasPortRaw {
		parsedPort, hasPort = parsePort(portRaw)
	}
	var parsedHost string
	var parsedAddrPort int
	var hasAddr bool
	if hasAddrRaw {
		parsedHost, parsedAddrPort, hasAddr = parseBindAddress(addrRaw)
	}

	var invalid []string
	if hasPortRaw && !hasPort {
		invalid = append(invalid, portSetting)
	}
	if hasAddrRaw && !hasAddr {
		invalid = append(invalid, bindAddrSetting)
	}
	if len(invalid) > 0 {
		return nil, newRefusal(RefusalBindInvalid, invalid)
	}

	if !explicitServe && role.Kind == "main+serve" {
		if !hasAddr {
			return nil, newRefusal(RefusalBindMissing, []string{bindAddrSetting})
		}
		if hasPort && parsedAddrPort == parsedPort {
			return nil, newRefusal(RefusalBindConflict, []string{bindAddrSetting, portSetting})
		}
		return &BindSnapshot{Host: parsedHost, Port: parsedAddrPort, From: bindAddrSetting}, nil
	}

	if serve != nil && serve.Port != nil {
		host := defaultHost
		if serve.Host != nil && *serve.Host != "" {
			host = *serve.Host
		}
		return &BindSnapshot{Host: host, Port: *serve.Port, From: "explicit"}, nil
	}

	explicitHost := ""
	if serve != nil && serve.Host != nil && *serve.Host != "" {
		explicitHost = *serve.Host
	}
	if hasPort {
		host := defaultHost
		if explicitHost != "" {
			host = explicitHost
		}
		return &BindSnapshot{Host: host, Port: parsedPort, From: portSetting}, nil
	}
	if hasAddr {
		host := parsedHost
		if explicitHost != "" {
			host = explicitHost
		}
		return &BindSnapshot{Host: host, Port: parsedAddrPort, From: bindAddrSetting}, nil
	}
	host := defaultHost
	if explicitHost != "" {
		host = explicitHost
	}
	return &BindSnapshot{Host: host, Port: defaultPort, From: "default"}, nil
}

func bodyLimitOf(settings map[string]string, serve *ExplicitServe) (*MaxBodyBytesSnapshot, *StartupRefusal) {
	raw, hasRaw := readSetting(settings, maxBodyBytesSetting)
	var parsed int64
	if hasRaw {
		var ok bool
		parsed, ok = parsePositiveInt64(raw)
		if !ok {
			return nil, newRefusal(RefusalBodyLimitInvalid, []string{maxBodyBytesSetting})
		}
	}
	if serve != nil && serve.MaxBodyBytes != nil {
		return &MaxBodyBytesSnapshot{Value: *serve.MaxBodyBytes, From: "explicit"}, nil
	}
	if !hasRaw {
		return &MaxBodyBytesSnapshot{Value: defaultMaxBodyBytes, From: "default"}, nil
	}
	return &MaxBodyBytesSnapshot{Value: parsed, From: maxBodyBytesSetting}, nil
}

func authModeOf(settings map[string]string, runtime string) (mode string, from string, refusal *StartupRefusal) {
	raw, hasRaw := readSetting(settings, authSetting)
	if hasRaw {
		switch raw {
		case "bearer", "none", "provider":
			mode = raw
			from = authSetting
		default:
			return "", "", newRefusal(RefusalAuthInvalid, []string{authSetting})
		}
	} else {
		if runtime == "function" {
			mode = "provider"
		} else {
			mode = "bearer"
		}
		from = "default"
	}
	if mode == "provider" && runtime != "function" {
		return "", "", newRefusal(RefusalAuthProviderOnHTTP, []string{authSetting})
	}
	return mode, from, nil
}

// Resolve runs the pure start-up contract resolver defined by wire/startup-v2.md §4.
// It performs no I/O and returns either a Snapshot or a StartupRefusal.
func Resolve(input ResolveInput) (*Snapshot, *StartupRefusal) {
	if input.Explicit != nil && input.Explicit.Serve != nil && input.Explicit.Mount != nil {
		panic("caravanrpc: explicit.Serve and explicit.Mount are mutually exclusive")
	}
	if input.Serving != nil && input.Phase != "client" {
		panic("caravanrpc: Serving is an input of phase client only")
	}

	known := make(map[string]knownWagon, len(input.Registrations))
	knownOrder := make([]string, 0, len(input.Registrations))
	var repeated []string
	for _, reg := range input.Registrations {
		if _, exists := known[reg.Interface]; exists {
			repeated = append(repeated, reg.Interface)
		} else {
			known[reg.Interface] = knownWagon{
				name:     reg.Interface,
				suffix:   startup.SettingSuffix(reg.Interface),
				provided: reg.Provided,
			}
			knownOrder = append(knownOrder, reg.Interface)
		}
	}

	// 1. role-invalid
	roleRaw, hasRole := readSetting(input.Settings, roleSetting)
	role, ok := parseRole(roleRaw, hasRole)
	if !ok {
		return nil, newRefusal(RefusalRoleInvalid, []string{roleSetting})
	}

	var serveRequest *ExplicitServe
	hasServeRequest := false
	mounted := false
	var named []string
	if input.Phase == "serve" && input.Explicit != nil {
		if input.Explicit.Serve != nil {
			serveRequest = input.Explicit.Serve
			hasServeRequest = true
			named = input.Explicit.Serve.Interfaces
		} else if input.Explicit.Mount != nil {
			hasServeRequest = true
			mounted = true
			named = input.Explicit.Mount.Interfaces
		}
	}

	var served []string
	if input.Phase == "serve" {
		if len(named) > 0 {
			served = named
		} else {
			served = role.Interfaces
		}
		if hasServeRequest && len(served) == 0 {
			return nil, newRefusal(RefusalRoleInvalid, []string{roleSetting})
		}
	}

	self := make(map[string]struct{})
	if input.Phase == "serve" {
		for _, n := range served {
			self[n] = struct{}{}
		}
	} else if input.Serving != nil {
		for _, n := range input.Serving {
			self[n] = struct{}{}
		}
	} else if input.Runtime == "process" {
		for _, n := range role.Interfaces {
			self[n] = struct{}{}
		}
	}

	// 2. setting-collision
	bySuffix := make(map[string][]string, len(known))
	for _, name := range knownOrder {
		w := known[name]
		bySuffix[w.suffix] = append(bySuffix[w.suffix], name)
	}
	var colliding []string
	for _, names := range bySuffix {
		if len(names) > 1 {
			colliding = append(colliding, names...)
		}
	}
	if len(colliding)+len(repeated) > 0 {
		return nil, newRefusal(RefusalSettingCollision, append(colliding, repeated...))
	}

	// 3. peers-invalid
	var invalidPeers []string
	table := make(map[string]peerEntry)
	if peersRaw, hasPeers := readSetting(input.Settings, peersSetting); hasPeers {
		parsed, ok := parsePeers(peersRaw)
		if !ok {
			invalidPeers = append(invalidPeers, peersSetting)
		} else {
			table = parsed
		}
	}
	direct := make(map[string]string)
	for _, name := range knownOrder {
		w := known[name]
		setting := peerSettingPrefix + w.suffix
		val, hasVal := readSetting(input.Settings, setting)
		if !hasVal {
			continue
		}
		if _, ok := parseBaseAddress(val); !ok {
			invalidPeers = append(invalidPeers, setting)
		} else {
			direct[name] = val
		}
	}
	for _, name := range knownOrder {
		entry, hasEntry := table[name]
		if !hasEntry || !entry.hasURLSetting {
			continue
		}
		if _, isSelf := self[name]; isSelf {
			continue
		}
		target, hasTarget := readSetting(input.Settings, entry.urlSetting)
		if hasTarget {
			if _, ok := parseBaseAddress(target); !ok {
				invalidPeers = append(invalidPeers, entry.urlSetting)
			}
		}
	}
	if len(invalidPeers) > 0 {
		return nil, newRefusal(RefusalPeersInvalid, invalidPeers)
	}

	// 4. indirection-unset
	var unset []string
	for _, name := range knownOrder {
		if _, isSelf := self[name]; isSelf {
			continue
		}
		entry, hasEntry := table[name]
		if !hasEntry {
			continue
		}
		if entry.hasURLSetting {
			if _, ok := readSetting(input.Settings, entry.urlSetting); !ok {
				unset = append(unset, entry.urlSetting)
			}
		}
		if entry.hasTokenSetting {
			if _, ok := readSetting(input.Settings, entry.tokenSetting); !ok {
				unset = append(unset, entry.tokenSetting)
			}
		}
	}
	if len(unset) > 0 {
		return nil, newRefusal(RefusalIndirectionUnset, unset)
	}

	lookup := &calleeLookup{
		settings: input.Settings,
		table:    table,
		self:     self,
		direct:   direct,
	}
	callees := make(map[string]CalleeSnapshot, len(known))
	for _, name := range knownOrder {
		callees[name] = calleeOf(lookup, known[name])
	}
	clients := make(map[string]CalleeSnapshot)
	if input.Explicit != nil {
		for name, args := range input.Explicit.Clients {
			w, ok := known[name]
			if !ok {
				panic(fmt.Sprintf("caravanrpc: explicit client for unknown interface %q", name))
			}
			clients[name] = explicitCallee(lookup, w, callees[name], args)
		}
	}

	if len(served) == 0 {
		// 13. token-invalid for the clients being built.
		if bad := malformedCredentials(input.Settings, input.Explicit, clients, nil); len(bad) > 0 {
			return nil, newRefusal(RefusalTokenInvalid, bad)
		}
		return &Snapshot{
			Role:    role,
			Served:  []string{},
			Callees: callees,
			Clients: clients,
		}, nil
	}

	// 5. auth-invalid, 6. auth-provider-on-http
	authMode, authFrom, ref := authModeOf(input.Settings, input.Runtime)
	if ref != nil {
		return nil, ref
	}

	// 7. bind-invalid, 8. bind-missing, 9. bind-conflict (standalone process listener only)
	var bind *BindSnapshot
	if input.Runtime == "process" && !mounted {
		bind, ref = bindOf(input.Settings, role, serveRequest, hasServeRequest)
		if ref != nil {
			return nil, ref
		}
	}

	// 10. body-limit-invalid
	var explicitServeArgs *ExplicitServe
	if input.Explicit != nil {
		explicitServeArgs = input.Explicit.Serve
	}
	maxBodyBytes, ref := bodyLimitOf(input.Settings, explicitServeArgs)
	if ref != nil {
		return nil, ref
	}

	// 11. no-provider
	var unprovided []string
	servedWagons := make([]knownWagon, 0, len(served))
	for _, name := range served {
		w, ok := known[name]
		if !ok || !w.provided {
			unprovided = append(unprovided, name)
		} else {
			servedWagons = append(servedWagons, w)
		}
	}
	if len(unprovided) > 0 {
		return nil, newRefusal(RefusalNoProvider, unprovided)
	}

	// 12. token-missing (a server never reads a peer entry's tokenSetting)
	servedTokens := make(map[string]string)
	if authMode == "bearer" {
		var missing []string
		for _, w := range servedWagons {
			if _, ok := readSetting(input.Settings, tokenSettingPrefix+w.suffix); ok {
				servedTokens[w.name] = tokenSettingPrefix + w.suffix
			} else if _, ok := readSetting(input.Settings, sharedSecretSetting); ok {
				servedTokens[w.name] = sharedSecretSetting
			} else {
				missing = append(missing, w.name)
			}
		}
		if len(missing) > 0 {
			return nil, newRefusal(RefusalTokenMissing, missing)
		}
	}

	// 13. token-invalid
	if bad := malformedCredentials(input.Settings, input.Explicit, clients, servedTokens); len(bad) > 0 {
		return nil, newRefusal(RefusalTokenInvalid, bad)
	}

	// Deduplicate and sort served interfaces.
	servedSet := make(map[string]struct{}, len(served))
	servedSorted := make([]string, 0, len(served))
	for _, n := range served {
		if _, dup := servedSet[n]; !dup {
			servedSet[n] = struct{}{}
			servedSorted = append(servedSorted, n)
		}
	}
	slices.Sort(servedSorted)

	return &Snapshot{
		Role:   role,
		Served: servedSorted,
		Bind:   bind,
		Auth: &AuthSnapshot{
			Mode:   authMode,
			From:   authFrom,
			Served: servedTokens,
		},
		MaxBodyBytes: maxBodyBytes,
		Callees:      callees,
		Clients:      clients,
	}, nil
}

func tokenSourceJSON(src *TokenSource) string {
	if src.Kind == "explicit" {
		return "explicit"
	}
	if src.Name == "explicit" {
		return "setting:explicit"
	}
	return src.Name
}

func calleeJSON(c CalleeSnapshot) map[string]any {
	switch c.Mode {
	case "local":
		return map[string]any{
			"mode":   "local",
			"reason": c.Reason,
		}
	case "function":
		return map[string]any{
			"mode":      "function",
			"url":       c.URL,
			"urlFrom":   c.URLFrom,
			"timeoutMs": c.TimeoutMs,
		}
	default:
		var tok any
		if c.Token != nil {
			tok = map[string]any{"from": tokenSourceJSON(c.Token)}
		}
		return map[string]any{
			"mode":      "http",
			"url":       c.URL,
			"urlFrom":   c.URLFrom,
			"token":     tok,
			"timeoutMs": c.TimeoutMs,
		}
	}
}

// SnapshotJSON converts s into the JSON-compatible map shape compared by the
// shared start-up vectors in wire/startup-v2.md §4.4.
func SnapshotJSON(s *Snapshot) map[string]any {
	roleIfaces := make([]string, len(s.Role.Interfaces))
	copy(roleIfaces, s.Role.Interfaces)

	served := make([]string, len(s.Served))
	copy(served, s.Served)

	var bind any
	if s.Bind != nil {
		bind = map[string]any{
			"address": fmt.Sprintf("%s:%d", s.Bind.Host, s.Bind.Port),
			"from":    s.Bind.From,
		}
	}

	var auth any
	if s.Auth != nil {
		servedAuth := make(map[string]any, len(s.Auth.Served))
		for iface, from := range s.Auth.Served {
			servedAuth[iface] = map[string]any{"from": from}
		}
		auth = map[string]any{
			"mode":   s.Auth.Mode,
			"from":   s.Auth.From,
			"served": servedAuth,
		}
	}

	var maxBody any
	if s.MaxBodyBytes != nil {
		maxBody = map[string]any{
			"value": s.MaxBodyBytes.Value,
			"from":  s.MaxBodyBytes.From,
		}
	}

	callees := make(map[string]any, len(s.Callees))
	for name, c := range s.Callees {
		callees[name] = calleeJSON(c)
	}

	clients := make(map[string]any, len(s.Clients))
	for name, c := range s.Clients {
		clients[name] = calleeJSON(c)
	}

	return map[string]any{
		"role": map[string]any{
			"kind":       s.Role.Kind,
			"interfaces": roleIfaces,
		},
		"served":       served,
		"bind":         bind,
		"auth":         auth,
		"maxBodyBytes": maxBody,
		"callees":      callees,
		"clients":      clients,
	}
}

package caravanrpc

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/paulxiep/caravan/conformance/wire"
)

const caravanPathPrefix = "/_caravan/"

type servingPlan struct {
	snapshot     *Snapshot
	server       *wire.Server
	maxBodyBytes int64
	own          func() func()
}

func prepareServing(rt *Runtime, by string, wagons []Servable, explicitServe *ExplicitServe) (*servingPlan, error) {
	if rt == nil {
		return nil, errors.New("caravanrpc: runtime must not be nil")
	}

	interfaces := make([]string, 0, len(wagons))
	if len(wagons) > 0 {
		rt.mu.Lock()
		rt.syncPinnedLocked()
		for _, w := range wagons {
			if isNilValue(w) {
				rt.mu.Unlock()
				return nil, errors.New("caravanrpc: servable descriptor must not be nil")
			}
			rt.registerMetaLocked(w, w.InterfaceName(), w.InterfaceVersion())
			interfaces = append(interfaces, w.InterfaceName())
		}
		rt.mu.Unlock()
	}

	var explicit *ResolveExplicit
	switch by {
	case "mount":
		explicit = &ResolveExplicit{
			Mount: &ExplicitMount{Interfaces: interfaces},
		}
	case "serve":
		var es ExplicitServe
		if explicitServe != nil {
			es = *explicitServe
		}
		es.Interfaces = interfaces
		explicit = &ResolveExplicit{Serve: &es}
	}

	settings := rt.snapshotSettingsInternal()
	snap, refusal := Resolve(ResolveInput{
		Settings:      settings,
		Runtime:       "process",
		Phase:         "serve",
		Registrations: rt.registrationsSnapshot(),
		Explicit:      explicit,
	})
	if refusal != nil {
		return nil, refusal
	}

	if refusal := rt.validateBootBindings(snap.Served, snap.Callees); refusal != nil {
		return nil, refusal
	}

	if len(snap.Served) == 0 {
		return &servingPlan{snapshot: snap}, nil
	}

	authMode := wire.AuthBearer
	if snap.Auth.Mode == "none" {
		authMode = wire.AuthNone
	}

	// Set SharedToken ONLY when auth.mode == "bearer" AND at least one served
	// interface selected CARAVAN_RPC_SHARED_SECRET (wire/startup-v2.md §7.1).
	sharedToken := ""
	if snap.Auth.Mode == "bearer" {
		for _, settingName := range snap.Auth.Served {
			if settingName == sharedSecretSetting {
				sharedToken = settings[sharedSecretSetting]
				break
			}
		}
	}

	srv, err := wire.NewServer(wire.ServerConfig{
		AuthMode:     authMode,
		SharedToken:  sharedToken,
		MaxBodyBytes: clampWireMaxBodyBytes(snap.MaxBodyBytes.Value),
		ErrorLog:     rt.errorLog,
	})
	if err != nil {
		return nil, err
	}

	for _, ifaceName := range snap.Served {
		entry := rt.findProvidedEntry(ifaceName)
		if entry == nil {
			return nil, newRefusal(RefusalNoProvider, []string{ifaceName})
		}
		ifaceToken := ""
		if snap.Auth.Mode == "bearer" {
			if settingName, ok := snap.Auth.Served[ifaceName]; ok && settingName != sharedSecretSetting {
				ifaceToken = settings[settingName]
			}
		}
		srv.RegisterInterface(rt.buildDynamicSpec(entry, ifaceToken))
	}

	return &servingPlan{
		snapshot:     snap,
		server:       srv,
		maxBodyBytes: snap.MaxBodyBytes.Value,
		own: func() func() {
			return rt.own(snap.Served)
		},
	}, nil
}

// clampWireMaxBodyBytes reserves one byte of headroom at math.MaxInt64 so
// conformance/wire/server.go's io.LimitReader(r.Body, s.maxBodyBytes+1) never
// wraps negative.
func clampWireMaxBodyBytes(n int64) int64 {
	if n == math.MaxInt64 {
		return math.MaxInt64 - 1
	}
	return n
}

// normalizeWireRequest validates Content-Length headers and combines repeated
// request header fields with ", " on a shallow request copy (with a cloned
// header map) before delegating to wire.Server, per wire/startup-v2.md §10.
// Authorization (which Step 2 must reject when repeated) and Content-Length
// (validated here) are preserved untouched; the caller's request is never mutated.
func normalizeWireRequest(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	vals := r.Header.Values("Content-Length")
	newCL := r.ContentLength
	hasCL := false
	if len(vals) > 0 {
		var canonical string
		hasCanonical := false
		for _, rawVal := range vals {
			for _, part := range strings.Split(rawVal, ",") {
				tok := strings.Trim(part, " \t")
				if tok == "" || !isAllASCII(tok, isASCIIDigit) {
					writeEarlyWireError(w, http.StatusBadRequest, wire.CodeBadRequest, "invalid Content-Length header")
					return nil, false
				}
				norm := strings.TrimLeft(tok, "0")
				if norm == "" {
					norm = "0"
				}
				if !hasCanonical {
					canonical = norm
					hasCanonical = true
				} else if norm != canonical {
					writeEarlyWireError(w, http.StatusBadRequest, wire.CodeBadRequest, "conflicting Content-Length headers")
					return nil, false
				}
			}
		}
		if hasCanonical {
			n, err := strconv.ParseInt(canonical, 10, 64)
			if err != nil {
				if errors.Is(err, strconv.ErrRange) {
					n = math.MaxInt64
				} else {
					writeEarlyWireError(w, http.StatusBadRequest, wire.CodeBadRequest, "invalid Content-Length header")
					return nil, false
				}
			}
			newCL = n
			hasCL = true
		}
	}

	hasRepeated := false
	for k, hvals := range r.Header {
		if len(hvals) > 1 && !strings.EqualFold(k, "Authorization") && !strings.EqualFold(k, "Content-Length") {
			hasRepeated = true
			break
		}
	}

	if (!hasCL || r.ContentLength == newCL) && !hasRepeated {
		return r, true
	}

	cp := *r
	if hasCL {
		cp.ContentLength = newCL
	}
	if hasRepeated {
		hdr := r.Header.Clone()
		for k, hvals := range hdr {
			if len(hvals) > 1 && !strings.EqualFold(k, "Authorization") && !strings.EqualFold(k, "Content-Length") {
				hdr[k] = []string{strings.Join(hvals, ", ")}
			}
		}
		cp.Header = hdr
	}
	return &cp, true
}

func writeEarlyWireError(w http.ResponseWriter, status int, code, message string) {
	raw, _ := json.Marshal(map[string]any{
		"ok": false,
		"error": wire.ErrorBody{
			Code:    code,
			Message: message,
		},
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(wire.HeaderWireVersion, wire.Version)
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.Header().Set("Connection", "close")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// Mounted serves Caravan Wire 2 routes inside an application-owned HTTP server
// per wire/startup-v2.md §10.
type Mounted struct {
	mu             sync.Mutex
	server         *wire.Server
	release        func()
	readyFlag      bool
	requestedDrain bool
	closed         bool
}

// Mount prepares Caravan Wire 2 routes for wagons (or the role's interfaces
// when none are passed) on DefaultRuntime.
func Mount(wagons ...Servable) (*Mounted, error) {
	return DefaultRuntime().Mount(wagons...)
}

// Mount prepares Caravan Wire 2 routes for wagons (or the role's interfaces
// when none are passed) on rt. Returns *StartupRefusal on any start-up refusal.
func (rt *Runtime) Mount(wagons ...Servable) (*Mounted, error) {
	plan, err := prepareServing(rt, "mount", wagons, nil)
	if err != nil {
		return nil, err
	}
	release := plan.own()
	plan.server.SetReady(true)
	plan.server.SetDraining(false)
	return &Mounted{
		server:    plan.server,
		release:   release,
		readyFlag: true,
	}, nil
}

// Matches reports whether path belongs to the Caravan Wire 2 route namespace.
func (m *Mounted) Matches(path string) bool {
	return strings.HasPrefix(path, caravanPathPrefix)
}

// ServeHTTP handles every /_caravan/ path via the Wire 2 server. For any other
// path it replies 404 Not Found without reading r.Body.
func (m *Mounted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !m.Matches(r.URL.Path) {
		http.NotFound(w, r)
		return
	}
	req, ok := normalizeWireRequest(w, r)
	if !ok {
		return
	}
	m.server.ServeHTTP(w, req)
}

// Wrap returns an http.Handler that dispatches /_caravan/ requests to m and
// delegates all other paths directly to next without touching r.Body.
func (m *Mounted) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.Matches(r.URL.Path) {
			m.ServeHTTP(w, r)
			return
		}
		if next != nil {
			next.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}

func (m *Mounted) drainingLocked() bool {
	return m.requestedDrain || m.closed
}

func (m *Mounted) syncWireLocked() {
	m.server.SetReady(m.readyFlag && !m.closed)
	m.server.SetDraining(m.drainingLocked())
}

// Ready reports whether the mounted routes are ready and not draining.
func (m *Mounted) Ready() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.readyFlag && !m.drainingLocked()
}

// Draining reports whether the mounted routes are currently draining (or closed).
func (m *Mounted) Draining() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.drainingLocked()
}

// SetReady updates readiness. A closed mount remains not ready and draining.
func (m *Mounted) SetReady(ready bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.readyFlag = ready
	m.syncWireLocked()
}

// SetDraining updates the host's drain request. A closed mount remains
// permanently draining even if SetDraining(false) is called.
func (m *Mounted) SetDraining(draining bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requestedDrain = draining
	m.syncWireLocked()
}

// Drain sets draining to true by default, or to draining[0] when provided.
func (m *Mounted) Drain(draining ...bool) {
	if len(draining) == 0 {
		m.SetDraining(true)
		return
	}
	m.SetDraining(draining[0])
}

// Close permanently marks the mount as draining and releases active-serving
// ownership for its interfaces. Close is idempotent.
func (m *Mounted) Close() error {
	m.mu.Lock()
	alreadyClosed := m.closed
	m.closed = true
	m.syncWireLocked()
	release := m.release
	m.mu.Unlock()
	if !alreadyClosed && release != nil {
		release()
	}
	return nil
}

package caravanrpc_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/conformance/wire/startup"
	caravanrpc "github.com/paulxiep/caravan/rpc/go"
)

type startupVectorFile struct {
	Format      string                 `json:"format"`
	WireVersion int                    `json:"wireVersion"`
	Casing      []startupCasingVector  `json:"casing"`
	Resolve     []startupResolveVector `json:"resolve"`
}

type startupCasingVector struct {
	Interface string `json:"interface"`
	Suffix    string `json:"suffix"`
}

type startupResolveVector struct {
	ID            string                      `json:"id"`
	Description   string                      `json:"description"`
	Runtime       string                      `json:"runtime"`
	Phase         string                      `json:"phase"`
	Settings      map[string]string           `json:"settings"`
	Registrations []startupRegistrationVector `json:"registrations"`
	Explicit      *startupExplicitVector      `json:"explicit"`
	Serving       []string                    `json:"serving"`
	Expect        startupExpectVector         `json:"expect"`
}

type startupRegistrationVector struct {
	Interface string  `json:"interface"`
	Provided  bool    `json:"provided"`
	Version   *string `json:"version"`
}

type startupExplicitVector struct {
	Clients map[string]startupExplicitClientVector `json:"clients"`
	Serve   *startupExplicitServeVector            `json:"serve"`
	Mount   *startupExplicitMountVector            `json:"mount"`
}

type startupExplicitClientVector struct {
	URL       *string `json:"url"`
	Token     *string `json:"token"`
	TimeoutMs *int64  `json:"timeout_ms"`
}

type startupExplicitServeVector struct {
	Interfaces   []string `json:"interfaces"`
	Port         *int     `json:"port"`
	Host         *string  `json:"host"`
	MaxBodyBytes *int64   `json:"maxBodyBytes"`
}

type startupExplicitMountVector struct {
	Interfaces []string `json:"interfaces"`
}

type startupExpectVector struct {
	Outcome  string         `json:"outcome"`
	Snapshot map[string]any `json:"snapshot"`
	Code     string         `json:"code"`
	Names    []string       `json:"names"`
}

func loadStartupVectors(t *testing.T) startupVectorFile {
	t.Helper()
	path := filepath.Join("..", "..", "conformance", "vectors", "startup.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var vf startupVectorFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	return vf
}

func normalizeSnapshotJSON(t *testing.T, snap *caravanrpc.Snapshot) map[string]any {
	t.Helper()
	raw, err := json.Marshal(caravanrpc.SnapshotJSON(snap))
	if err != nil {
		t.Fatalf("marshal SnapshotJSON: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal normalized SnapshotJSON: %v", err)
	}
	return out
}

func toResolveInput(v startupResolveVector) caravanrpc.ResolveInput {
	regs := make([]caravanrpc.Registration, len(v.Registrations))
	for i, r := range v.Registrations {
		regs[i] = caravanrpc.Registration{
			Interface: r.Interface,
			Provided:  r.Provided,
			Version:   r.Version,
		}
	}
	var exp *caravanrpc.ResolveExplicit
	if v.Explicit != nil {
		exp = &caravanrpc.ResolveExplicit{}
		if v.Explicit.Clients != nil {
			exp.Clients = make(map[string]caravanrpc.ExplicitClient, len(v.Explicit.Clients))
			for name, c := range v.Explicit.Clients {
				exp.Clients[name] = caravanrpc.ExplicitClient{
					URL:       c.URL,
					Token:     c.Token,
					TimeoutMs: c.TimeoutMs,
				}
			}
		}
		if v.Explicit.Serve != nil {
			exp.Serve = &caravanrpc.ExplicitServe{
				Interfaces:   v.Explicit.Serve.Interfaces,
				Port:         v.Explicit.Serve.Port,
				Host:         v.Explicit.Serve.Host,
				MaxBodyBytes: v.Explicit.Serve.MaxBodyBytes,
			}
		}
		if v.Explicit.Mount != nil {
			exp.Mount = &caravanrpc.ExplicitMount{
				Interfaces: v.Explicit.Mount.Interfaces,
			}
		}
	}
	return caravanrpc.ResolveInput{
		Settings:      v.Settings,
		Runtime:       v.Runtime,
		Phase:         v.Phase,
		Registrations: regs,
		Explicit:      exp,
		Serving:       v.Serving,
	}
}

func TestStartupVectorsResolveAndCasing(t *testing.T) {
	vf := loadStartupVectors(t)

	if vf.Format != "build.caravanserai.rpc.startup-vectors" {
		t.Fatalf("format = %q, want %q", vf.Format, "build.caravanserai.rpc.startup-vectors")
	}
	if vf.WireVersion != 2 {
		t.Fatalf("wireVersion = %d, want 2", vf.WireVersion)
	}
	if len(vf.Casing) != 16 {
		t.Fatalf("len(casing) = %d, want 16", len(vf.Casing))
	}
	if len(vf.Resolve) != 135 {
		t.Fatalf("len(resolve) = %d, want 135", len(vf.Resolve))
	}

	t.Run("casing", func(t *testing.T) {
		for _, c := range vf.Casing {
			if got := startup.SettingSuffix(c.Interface); got != c.Suffix {
				t.Errorf("SettingSuffix(%q) = %q, want %q", c.Interface, got, c.Suffix)
			}
		}
	})

	seenIDs := make(map[string]struct{}, len(vf.Resolve))
	phaseRuntimeCounts := make(map[string]int)
	seenRefusalCodes := make(map[caravanrpc.RefusalCode]bool)

	for _, v := range vf.Resolve {
		if _, dup := seenIDs[v.ID]; dup {
			t.Fatalf("duplicate resolve vector id %q", v.ID)
		}
		seenIDs[v.ID] = struct{}{}
		phaseRuntimeCounts[v.Phase+"/"+v.Runtime]++

		v := v
		t.Run(v.ID, func(t *testing.T) {
			snap, refusal := caravanrpc.Resolve(toResolveInput(v))
			switch v.Expect.Outcome {
			case "snapshot":
				if refusal != nil {
					t.Fatalf("unexpected refusal: code=%q names=%v line=%q", refusal.Code, refusal.Names, refusal.Line)
				}
				if snap == nil {
					t.Fatalf("expected non-nil snapshot")
				}
				got := normalizeSnapshotJSON(t, snap)
				for k, wantVal := range v.Expect.Snapshot {
					gotVal, ok := got[k]
					if !ok {
						t.Errorf("snapshot missing key %q; full=%v", k, got)
						continue
					}
					if !reflect.DeepEqual(gotVal, wantVal) {
						gotBytes, _ := json.Marshal(gotVal)
						wantBytes, _ := json.Marshal(wantVal)
						t.Errorf("snapshot[%q] mismatch:\n  got:  %s\n  want: %s", k, string(gotBytes), string(wantBytes))
					}
				}
			case "refusal":
				if snap != nil {
					t.Fatalf("expected refusal %q, got snapshot %+v", v.Expect.Code, caravanrpc.SnapshotJSON(snap))
				}
				if refusal == nil {
					t.Fatalf("expected refusal %q, got nil", v.Expect.Code)
				}
				seenRefusalCodes[refusal.Code] = true
				if string(refusal.Code) != v.Expect.Code {
					t.Fatalf("refusal code = %q, want %q (line=%q)", refusal.Code, v.Expect.Code, refusal.Line)
				}
				wantNames := v.Expect.Names
				if wantNames == nil {
					wantNames = []string{}
				}
				gotNames := refusal.Names
				if gotNames == nil {
					gotNames = []string{}
				}
				if !reflect.DeepEqual(gotNames, wantNames) {
					t.Fatalf("refusal names = %v, want %v (line=%q)", gotNames, wantNames, refusal.Line)
				}
				prefix := "caravan-rpc: refused: " + v.Expect.Code
				if !strings.HasPrefix(refusal.Line, prefix) {
					t.Fatalf("refusal line = %q, want prefix %q", refusal.Line, prefix)
				}
			default:
				t.Fatalf("unknown expect.outcome %q", v.Expect.Outcome)
			}
		})
	}

	wantCounts := map[string]int{
		"client/process":  81,
		"serve/process":   44,
		"serve/function":  9,
		"client/function": 1,
	}
	if !reflect.DeepEqual(phaseRuntimeCounts, wantCounts) {
		t.Fatalf("phase/runtime counts = %v, want %v", phaseRuntimeCounts, wantCounts)
	}

	resolverRefusalCodes := []caravanrpc.RefusalCode{
		caravanrpc.RefusalRoleInvalid,
		caravanrpc.RefusalSettingCollision,
		caravanrpc.RefusalPeersInvalid,
		caravanrpc.RefusalIndirectionUnset,
		caravanrpc.RefusalAuthInvalid,
		caravanrpc.RefusalAuthProviderOnHTTP,
		caravanrpc.RefusalBindInvalid,
		caravanrpc.RefusalBindMissing,
		caravanrpc.RefusalBindConflict,
		caravanrpc.RefusalBodyLimitInvalid,
		caravanrpc.RefusalNoProvider,
		caravanrpc.RefusalTokenMissing,
		caravanrpc.RefusalTokenInvalid,
	}
	if len(resolverRefusalCodes) != 13 {
		t.Fatalf("expected 13 resolver refusal codes")
	}
	for _, code := range resolverRefusalCodes {
		if !seenRefusalCodes[code] {
			t.Errorf("resolver refusal code %q was never exercised by startup.json", code)
		}
	}
}

func TestResolveEdgeCases(t *testing.T) {
	billingReg := []caravanrpc.Registration{{Interface: "Billing", Provided: true}}

	t.Run("huge-max-body-bytes-clamped", func(t *testing.T) {
		for _, raw := range []string{
			"999999999999999999999999999999",
			"9223372036854775808", // math.MaxInt64 + 1
		} {
			snap, ref := caravanrpc.Resolve(caravanrpc.ResolveInput{
				Runtime: "process",
				Phase:   "serve",
				Settings: map[string]string{
					"CARAVAN_RPC_ROLE":           "serve:Billing",
					"CARAVAN_RPC_SHARED_SECRET":  "s",
					"CARAVAN_RPC_MAX_BODY_BYTES": raw,
				},
				Registrations: billingReg,
			})
			if ref != nil || snap == nil || snap.MaxBodyBytes == nil || snap.MaxBodyBytes.Value != (1<<63-1) {
				t.Errorf("max_body_bytes=%q: got snap=%v ref=%+v, want clamped MaxInt64", raw, snap, ref)
			}
		}
	})

	t.Run("huge-timeout-ms-clamped", func(t *testing.T) {
		for _, peers := range []string{
			`{"Billing":{"mode":"http","url":"http://billing:8080","timeout_ms":999999999999999999999999999999}}`,
			`{"Billing":{"mode":"http","url":"http://billing:8080","timeout_ms":9223372036854775808}}`,
		} {
			snap, ref := caravanrpc.Resolve(caravanrpc.ResolveInput{
				Runtime:       "process",
				Phase:         "client",
				Settings:      map[string]string{"CARAVAN_RPC_PEERS": peers},
				Registrations: billingReg,
			})
			if ref != nil || snap == nil || snap.Callees["Billing"].TimeoutMs != (1<<63-1) {
				t.Errorf("peers=%q: got snap=%v ref=%+v, want clamped MaxInt64", peers, snap, ref)
			}
		}
	})

	t.Run("peers-duplicate-keys-lone-surrogates-non-utf8", func(t *testing.T) {
		cases := []struct {
			name  string
			peers string
		}{
			{"duplicate-top-key", `{"Billing":{"mode":"inproc"},"Billing":{"mode":"inproc"}}`},
			{"duplicate-entry-key", `{"Billing":{"mode":"http","url":"http://a:1","url":"http://b:2"}}`},
			{"lone-high-surrogate", `{"Billing":{"mode":"http","url":"http://a:1/\uD800"}}`},
			{"lone-low-surrogate", `{"Billing":{"mode":"http","url":"http://a:1/\uDC00"}}`},
			{"non-utf8-bytes", "{\"Billing\":{\"mode\":\"http\",\"url\":\"http://a:1/\xff\"}}"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				snap, ref := caravanrpc.Resolve(caravanrpc.ResolveInput{
					Runtime:       "process",
					Phase:         "client",
					Settings:      map[string]string{"CARAVAN_RPC_PEERS": tc.peers},
					Registrations: billingReg,
				})
				if snap != nil || ref == nil || ref.Code != caravanrpc.RefusalPeersInvalid {
					t.Fatalf("got snap=%v ref=%+v, want %s", snap, ref, caravanrpc.RefusalPeersInvalid)
				}
			})
		}
	})

	t.Run("setting-explicit-vs-explicit-argument", func(t *testing.T) {
		explicitURL := "http://arg:9000"
		explicitTok := "arg-tok"

		// 1. urlSetting / tokenSetting named literally "explicit" -> "setting:explicit".
		snap, ref := caravanrpc.Resolve(caravanrpc.ResolveInput{
			Runtime: "process",
			Phase:   "client",
			Settings: map[string]string{
				"CARAVAN_RPC_PEERS": `{"Billing":{"mode":"http","urlSetting":"explicit","tokenSetting":"explicit"}}`,
				"explicit":          "http://from-setting:8080",
			},
			Registrations: billingReg,
			Explicit: &caravanrpc.ResolveExplicit{
				Clients: map[string]caravanrpc.ExplicitClient{"Billing": {}},
			},
		})
		if ref != nil || snap == nil {
			t.Fatalf("setting:explicit resolve failed: snap=%v ref=%+v", snap, ref)
		}
		got := normalizeSnapshotJSON(t, snap)
		clients := got["clients"].(map[string]any)
		billing := clients["Billing"].(map[string]any)
		if billing["urlFrom"] != "explicit" {
			t.Fatalf("urlFrom = %v, want explicit", billing["urlFrom"])
		}
		tok := billing["token"].(map[string]any)
		if tok["from"] != "setting:explicit" {
			t.Fatalf("token.from = %v, want setting:explicit", tok["from"])
		}

		// 2. Explicit code arguments -> "explicit" (distinct from "setting:explicit").
		snap2, ref2 := caravanrpc.Resolve(caravanrpc.ResolveInput{
			Runtime: "process",
			Phase:   "client",
			Settings: map[string]string{
				"CARAVAN_RPC_PEERS": `{"Billing":{"mode":"http","urlSetting":"explicit","tokenSetting":"explicit"}}`,
				"explicit":          "http://from-setting:8080",
			},
			Registrations: billingReg,
			Explicit: &caravanrpc.ResolveExplicit{
				Clients: map[string]caravanrpc.ExplicitClient{
					"Billing": {URL: &explicitURL, Token: &explicitTok},
				},
			},
		})
		if ref2 != nil || snap2 == nil {
			t.Fatalf("explicit args resolve failed: snap=%v ref=%+v", snap2, ref2)
		}
		got2 := normalizeSnapshotJSON(t, snap2)
		billing2 := got2["clients"].(map[string]any)["Billing"].(map[string]any)
		if billing2["urlFrom"] != "explicit" {
			t.Fatalf("urlFrom = %v, want explicit", billing2["urlFrom"])
		}
		tok2 := billing2["token"].(map[string]any)
		if tok2["from"] != "explicit" {
			t.Fatalf("token.from = %v, want explicit", tok2["from"])
		}
	})
}

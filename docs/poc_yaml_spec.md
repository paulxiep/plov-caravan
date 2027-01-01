# PoC yaml spec — entries + seams + per-target dispatch

> **The format is defined elsewhere.** [definition-reference.md](definition-reference.md) is the authority on what a `caravan.yaml` holds. It is generated from the tables that `caravan validate` uses. This file is the earlier design behind the format, kept for its reasoning. Where the two differ, the reference is right. The passages that described the keys, and those that the code is known to contradict, have been removed.
>
> Names have changed since: what this file calls `lambda` for a seam is `function`, and a seam is also called a wagon. `compile`, `up` and `down` are not available in this build.

> Restructured to a "seam-first" model: the SDK call sites (interfaces) are the atomic unit of caravan's vocabulary. Yaml declares the user's entry points + the seams that exist + the per-target dispatch decision for each seam. Containers are *derived* from those decisions, not declared.
>
> Read order: [thesis.md](thesis.md) → [poc_rpc_sdk.md](poc_rpc_sdk.md) → [poc_groups_to_code.md](poc_groups_to_code.md) → this file.

## Model — first principles

If caravan didn't exist, user code uses direct function calls; the whole app compiles into one binary; one container; monolith. That's the baseline.

Caravan's power is that the user can wrap any internal function call site in the SDK (`@wagon` / `provide(...)` / `client::<X>()` — see [poc_rpc_sdk.md](poc_rpc_sdk.md)) and that call site becomes a **seam**: a candidate split point. Per seam, per target, yaml decides:

- `inproc` — provider stays in the entry's binary. No new deploy unit.
- `container` — provider becomes its own container (compose service in dev; Fargate in cloud).
- `lambda` — provider becomes its own Lambda function. Cloud only.

So the user picks the deploy topology by writing yaml decisions per seam per target. Same source, different lives.

**Two yaml top-level constructs map to deploy units**:

| Construct | What it is | Has its own |
|---|---|---|
| **entry** | A user-defined deploy root: an HTTP endpoint, a queue worker, a cron job. | Source path, triggers, resource-usage list |
| **seam** | An `@wagon` declared in code. *May* be split off into its own deploy unit per target; otherwise stays inproc inside the entry. | Provider, callers |

When a seam stays `inproc`, no new deploy unit. When a seam is `container` or `lambda`, it is a separate deploy unit.

## Scope: one caravan.yaml = one VPC

One repo, one caravan.yaml, one VPC. All entries + all split-off seams share that network boundary. Multi-VPC apps require multiple yamls. Caravan does not coordinate across yamls.

## What the yaml specifies

See [definition-reference.md](definition-reference.md) for every key, and [`examples/`](../examples) for complete files.

## What caravan derives (instead of asking)

How each process reaches the wagons it calls. Only the entries that call a wagon are told about it, and an in-process wagon is in the table too. See [Wagons a process calls](definition-reference.md#wagons-a-process-calls).

## Dockerfile ownership

**Caravan does NOT generate Dockerfiles.** The image of an entry is that of its service in the compose file.

Algorithmic Dockerfile generation is rejected: too much per-language variance (base images, build steps, CGO flags, GPU runtimes, custom toolchains). User's Dockerfile is the contract surface.

## Manifest patching

Removed. Nothing patches a manifest in this build: an application names the SDK among its own dependencies, as the [README](../README.md#quickstart) shows.

## Worked example — `smart-query`

User code (one crate; everything in `./api`, the Embedder sub-crate also exists at `./embedder` for the split case):

```
smart-query/
├── caravan.yaml
├── Cargo.toml                       ← workspace: members = ["api", "embedder"]
├── api/
│   ├── Cargo.toml                   ← depends on embedder (path-dep)
│   └── src/                         ← HTTP handler + client::<Embedder>() + (when monolith) provide(Embedder, ...)
└── embedder/
    ├── Cargo.toml
    └── src/                         ← Embedder trait + EmbedderImpl + provide()
```

Its yaml was written in the earlier format, which `caravan validate` refuses, and has been removed.

### Per-target topology

| Target | Deploy units | api's `CARAVAN_RPC_PEERS` (Embedder entry) |
|---|---|---|
| dev-monolith | 1 compose service (`api`) + opensearch + ollama | `{ Embedder: { mode: inproc } }` |
| dev-split | 2 compose services (`api` + `embedder`) + opensearch + ollama | `{ Embedder: { mode: http, url: http://embedder:8080 } }` |

User's Rust source in `./api/src/lib.rs` calls `let e = client::<Embedder>(); e.embed(...)` — same line in both targets. SDK reads `CARAVAN_RPC_PEERS` at runtime to pick dispatch mode.

## Extensibility — three ≤3-line diffs

Removed: the three examples used keys and placements that the format does not have. A change of topology is still a change of a few lines, as in the two targets of the [README](../README.md#3-declare-targets-in-caravanyaml-and-check-them).

## Testability — end-to-end definition

The PoC is testable end-to-end when **all** of the following hold:

1. **`caravan-rpc` SDK exists in all 4 languages** (Python, Rust, TypeScript, Go), each with unit tests proving inproc and http dispatch modes work against a controlled peer table.
2. **A reference app exists** matching the worked example above (Rust source for `./api` + `./embedder`).
3. **The caravan compiler** emits the correct `CARAVAN_RPC_PEERS` per deploy unit per target.
4. *(Removed with the patching of manifests.)*
5. **`docker compose up`** succeeds on `dev-monolith` and `dev-split`.
6. **Same external endpoint, same response**: `curl -X POST http://localhost:8080/query -d '{"text":"hello"}'` returns the same payload (modulo timestamps / request IDs) on both `dev-monolith` and `dev-split`.
7. **Dispatch mode is observable in embedder logs**: `dev-monolith` shows `[caravan-rpc] Embedder.embed via INPROC`; `dev-split` shows `[caravan-rpc] Embedder.embed via HTTP from api`. **Load-bearing verification.**
8. **No source-code edit between targets.** `git diff -- api/src/ embedder/src/` shows zero lines.

### Implementation order (out of this doc's scope)

1. `caravan-rpc-{python, rust, typescript, go}` libraries.
2. Caravan compiler — phases 1–5 per [ir.md §3](ir.md#L200); phase 4 must compute `CARAVAN_RPC_PEERS` per deploy unit.
3. Compose + HCL emitters.
4. Reference app `smart-query`.
5. E2E test harness.

## Two-sided truth model

The yaml is the source of truth for the **deploy graph**: which entries exist, which seams exist, what resources they bind, how seams dispatch per target. The yaml is NOT the source of truth for **interface shapes**: those live in code, declared via the SDK's per-language mechanism (`@wagon` / `#[wagon]` / `defineInterface` / `interface + go:generate`). The `seams:` block names the seams; it does not redeclare method signatures.

## Out of PoC scope

The following are deliberately cut from PoC. All are recoverable from [ir.md](ir.md) and the full per-language mapping docs.

**Container-level fields not in PoC**: explicit `cpu:`, `memory:`, `replicas:`, `image:` (phase-4 defaults apply); per-target `env:` overrides (use `secret:` resources instead).

**Resource-level fields not in PoC**: `lifecycle:`, `composition: by-id` (v1 hybrid-debug feature).

**Target-level fields not in PoC**: `vars:`, `ci:`, `account_id:`.

**Resource types not in PoC**: `topic` (use `queue` with multiple consumers); `static_site`; `cloud_only`. See [poc_groups_to_code.md "Out of PoC scope"](poc_groups_to_code.md#out-of-poc-scope).

**Trigger types not in PoC**: `topic`, `bucket_event`.

**Seam features not in PoC**: chained seams (a seam that calls another seam — splits compose to chains of deploy units); multi-provider seams (load-balanced or geographically-routed); seam-level Cargo feature gating (PoC accepts that the entry's binary carries dead provider code when seam is split — size cost only).

**RPC features deferred** (per [poc_rpc_sdk.md §7](poc_rpc_sdk.md#7-out-of-poc-scope)): streaming RPC, bidirectional RPC, runtime-validated codegen for Python/TS, IDL files, retry/circuit-breaker policies, trace propagation.

## What changed vs prior revisions (now in `poc_yaml_spec_old.md`)

Removed:
- The per-target `containers:` map that listed sources + dockerfile + uses + triggers for each container.
- The implicit "container is the unit of yaml" framing.
- Conflated `uses:` field that mixed cloud resources and SDK interfaces.

Added:
- `entries:` (top-level) — root deploy units defined once, referenced per target.
- `seams:` (top-level) — SDK interfaces declared once, dispatch decided per target.
- Per-target `seams: { <name>: inproc | container | lambda }` map — the per-seam, per-target packaging decision.

The thesis's three orthogonal dimensions remain expressed:
- **Packaging** → seam decisions (`inproc` vs split).
- **Placement** → `target.runtime` + entry deploy choice.
- **Composition** → the resource's `composition`, `target.default_composition` and the target's overrides ([which goes first](definition-reference.md#how-a-resource-is-provided)).

## IR delta from [ir.md](ir.md)

The IR's `Module` + `Bundle` two-layer split collapses into the entries + seams shape above. The IR's `Interface` struct stays in code and is not redeclared. 4 new ResourceKinds (`cache`, `stream`, `search`, `llm`) still apply.

Upstream IR docs are not in sync yet — they retain the original Module + Bundle structure for v1+. See [`ir.md` top-of-file](ir.md) PoC-narrowing note.

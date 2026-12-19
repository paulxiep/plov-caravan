# Caravan RPC Wire Specification — Version 2

**Protocol identity:** `build.caravanserai.rpc`
**Wire major version:** `2`
**Status:** Authoritative for Wire 2 SDKs, external callers, and the conformance kit.

This specification defines the HTTP/JSON wire convention spoken between a caller and a serving side of a split Caravan wagon, along with the `Conformance` reference interface, declarative vector format, and external client-driver protocol.

How a process starts around the wire (its settings, roles, listen address, authentication mode, caller lookup, lifecycle and start-up refusals) is defined in [`startup-v2.md`](startup-v2.md).

---

## 1. Endpoints and Naming

- **RPC call:** `POST {base}/_caravan/rpc/{Interface}/{method}`
  - `{Interface}` matches `^[A-Z][A-Za-z0-9]*$`.
  - `{method}`, parameter names, and struct field names match `^[a-z][a-z0-9_]*$`.
  - Wire names are carried as written. SDKs may map them to idiomatic language casing at compile or generation time.
- **Readiness / health:** `GET {base}/_caravan/health`
  - Unauthenticated probe.
  - Returns HTTP `200` with `{"ok": true}` when every served interface has a registered implementation and the server is not draining.
  - Returns HTTP `503` with `{"ok": false, "error": {"code": "unavailable", "message": "..."}}` while starting or draining.
  - The response body **must not** contain interface or method names.
  - Always includes `Content-Type: application/json` and `X-Caravan-Rpc-Version: 2`.

---

## 2. Headers

### Request headers

| Header | Required | Rule |
|---|---|---|
| `Content-Type` | Yes (for RPC) | Media type must be `application/json` (parameters such as `; charset=utf-8` are permitted). |
| `X-Caravan-Rpc-Version` | Yes | Must be `"2"`. |
| `X-Caravan-Rpc-Interface` | Yes | `<Interface>` bare when no committed interface description exists, or `<Interface>@<M.n.p>` (the description's identity, [`interface.md`](interface.md) §8) when built against an interface description. |
| `Authorization` | When bearer auth is active | `Bearer <token>` (exact `"Bearer "` prefix followed by a non-empty token). Omitted when auth mode is `none`, or when the callee is a function address whose requests the platform signs (auth mode `provider`, [`startup-v2.md`](startup-v2.md) §7). |
| `traceparent` | No | Optional W3C Trace Context header. Never rejected by the server; made available to the implementation and forwarded on outbound wire calls. |
| `tracestate` | No | Optional W3C Trace Context header. Never rejected by the server; made available to the implementation and forwarded on outbound wire calls. |

### Response headers

Every response from `/_caravan/rpc/{Interface}/{method}` (across all 8 check steps) and `/_caravan/health` **must** carry:

- `Content-Type: application/json`
- `X-Caravan-Rpc-Version: 2`

---

## 3. Envelopes and Value Encoding

### Request envelope

```json
{
  "args": {
    "<param_name>": "<value>"
  }
}
```

- The request body must be a valid UTF-8 JSON object with **only** the top-level key `"args"`.
- `"args"` must be a JSON object (`{...}`). Positional arrays, missing `"args"`, or unknown top-level keys (such as `"kwargs"`) are rejected with `400 bad-request`.
- No trailing tokens after the JSON object are permitted.

### Values

| Logical type | JSON wire encoding | Validation rule |
|---|---|---|
| `null` | `null` | Permitted only for nullable parameters/fields or void results. |
| `boolean` | `true` / `false` | Strict JSON boolean (not integer `0`/`1`). |
| `integer` | JSON integer number | Must lie within `[-9007199254740991, 9007199254740991]` (`±(2^53 − 1)`). An integer token has no fraction or exponent. For example, `7` is valid and `7.0` and `7e0` yield `400 bad-argument` for an integer argument. |
| `number` | JSON number | Finite IEEE-754 floating-point number (`NaN` and `±Infinity` are invalid). |
| `string` | JSON string | Any sequence of Unicode scalar values: no unpaired surrogate (see "JSON text"). |
| `bytes` | JSON string | RFC 4648 §4 standard base64 (`+`, `/`) **with `=` padding**, no whitespace or newlines, no URL-safe `-_`, and zeroed trailing pad bits. Applies both top-level and inside nested structs, lists, and maps. |
| `list<T>` | JSON array | Each element validated as `T`. |
| `map<string, T>` | JSON object | String keys, each once; each value validated as `T`. |
| `struct` | JSON object | Field names match `^[a-z][a-z0-9_]*$`. |
| `enum` | JSON string | Must match a declared enum member. |

**Optional vs. nullable parameters:**

- An **optional** parameter has a default value and may be omitted from `"args"`; when omitted, the server substitutes its default. Passing `null` for a non-nullable optional parameter is `400 bad-argument`.
- A **nullable** parameter without a default **must** be present in `"args"` (its value may be `null`). Omitting a required nullable parameter is `400 bad-argument`.
- A parameter may be both optional and nullable (`default: null`).

### JSON text

Every message, in both directions, is one JSON text under three rules. They hold at every depth: the envelope, arguments, results, maps and every error's `details`. A caller or provider in one language can then rely on what one in any other does with the same bytes.

1. **Unique names.** Within each object, every member name must be distinct after its escapes are decoded. Names are compared exactly, as sequences of Unicode scalar values: case sensitively, and with no Unicode normalization. A repeated name is invalid even when its values are equal.
2. **Whole characters.** The text must be valid UTF-8. After escapes are decoded, every member name and string value must consist of Unicode scalar values. A high surrogate escape immediately followed by a low one (`"\ud83d\ude00"`) is one character; any other surrogate is invalid. An implementation must reject such data before a conversion could replace, omit or merge it. U+FFFD itself is an ordinary character.
3. **Depth.** At most 256 arrays and objects may be open at once. The envelope counts as 1, an empty array or object counts as any other, and scalars, names and siblings count for nothing. An implementation must accept every otherwise valid message that nests 256 deep, within its other limits, and must refuse one that nests 257 deep, whatever its JSON library's default.

Many JSON libraries follow none of the three by default: they keep the last of two equal names, replace half of a surrogate pair, and stop at a depth of their own (64, 127 or the size of a call stack).

| Where the fault is | What happens |
|---|---|
| A request that is not valid UTF-8 or JSON, nests deeper than 256, or has a fault in the envelope's own names | `400 bad-request` (Step 6) |
| A repeated name or an unpaired surrogate inside an otherwise valid `"args"` object, an argument's name included | `400 bad-argument` (Step 7). The provider does not run |
| Arguments a caller cannot encode under the rules | The caller refuses the call with its contract error (status `0`, `bad-argument`) before anything is sent |
| A result, or an error's code, message or details, that a provider cannot encode | `500 internal`, a complete envelope, and a report on the serving side |
| A `200` answer, in its `details` too | `transport` (§5): never a remote error, and never part of a result |
| The body of any other status | The HTTP status alone decides the category (§5). A caller takes `error.code` and `error.message` **only** when both Wire 2 response headers are unambiguously present (`Content-Type` media type `application/json`, parameters such as `; charset=utf-8` permitted, and single `X-Caravan-Rpc-Version: 2`, rejecting missing or conflicting repeated values), the HTTP transfer completes without truncation, and the whole body is a valid Wire 2 error envelope (`ok: false`, exact keys, non-empty string `code`, string `message`, optional `details`) keeping every rule here including finite IEEE-754 numbers. Otherwise `code` is `""` and nothing is repaired |

When a request has several faults, the earliest step wins: a repeated argument in a text that also nests too deep is `400 bad-request`.

Numbers have no limit of their own here: an integer of any length is valid JSON. One that its declared type cannot hold is `400 bad-argument` in a request and `transport` in a `200` answer. A number outside the finite IEEE-754 double range (such as `1e400`) inside `"details"` invalidates a `200` error envelope (`transport`) and invalidates a non-`200` error envelope (`code: ""`).

The shared cases (§7) show the rules on what an implementation reads. What it must show by its own tests: that it writes nothing that breaks a rule, that a body of another status that breaks one gives no `code`, and that a typed value (a type that contains itself) is read and written 256 levels deep.

**Changed within Wire 2.** Builds made before these rules may keep the last of two equal names, replace or pass on half of a surrogate pair, and differ in the depth they accept (some stop at 127). A message that keeps the rules means what it always did, but one nested deeper than 127 needs the newer build on both sides. A message that breaks them, which an older build may have served, is now refused.

### Response envelopes

- **Success (HTTP `200`):**
  ```json
  {"ok": true, "result": <value>}
  ```
  `"result"` is always present (`null` for methods returning nothing).
- **Logical error (HTTP `200`):**
  ```json
  {"ok": false, "error": {"code": "<string>", "message": "<string>", "details": <optional value>}}
  ```
  The method ran and returned/raised a logical failure. `"code"` is a declared error name or the language's error type name; `"details"` is omitted when absent. A logical error is **not** a `5xx`.
- **Wire / infrastructure error (HTTP `4xx` / `5xx`):**
  ```json
  {"ok": false, "error": {"code": "<code>", "message": "<string>"}}
  ```
  Servers omit `"details"` on standard infrastructure refusals; callers validating non-`200` replies accept an optional `"details"` member (subject to §3 JSON text and finite-number rules) as part of the single Wire 2 error envelope grammar.

| HTTP status | `error.code` | Meaning |
|---:|---|---|
| `400` | `unsupported-version` | Missing or unsupported `X-Caravan-Rpc-Version` header. |
| `400` | `interface-mismatch` | Missing, mismatched, or incompatible `X-Caravan-Rpc-Interface` header. |
| `400` | `bad-request` | Invalid `Content-Type`, malformed UTF-8/JSON, more than 256 levels of nesting, non-object root, repeated or unknown top-level key, or non-object `"args"`. |
| `400` | `bad-argument` | Unknown parameter, missing required parameter, wrong type, `null` for non-nullable parameter, integer outside `±(2^53 − 1)`, invalid base64, a repeated name or an unpaired surrogate, or invalid enum/struct field. |
| `401` | `unauthenticated` | Missing, malformed, or invalid bearer token. |
| `404` | `unknown-interface` | `{Interface}` is not registered on this server. |
| `404` | `unknown-method` | `{method}` is not registered on `{Interface}`. |
| `413` | `payload-too-large` | Request body exceeds server's `max_body_bytes` (default `4 MiB` = `4,194,304` bytes). |
| `500` | `internal` | Failure outside the method (such as an unhandled server panic or unserializable result). |
| `503` | `unavailable` | Server is starting (not ready) or draining after a stop signal. |

---

## 4. Server Check-Order Precedence

Every Wire 2 server **must** execute the following 8 checks in exact order. No request body bytes may be read or buffered before Step 6.

| Step | Check | Reads body? | Failure HTTP status & `error.code` | Rule |
|---:|---|---|---|---|
| 1 | **Wire version** (`X-Caravan-Rpc-Version`) | No | `400` `unsupported-version` | Header missing or not `"2"`. |
| 2 | **Authentication** (`Authorization`) | No | `401` `unauthenticated` | Active when bearer auth is configured (skipped when auth mode is `none`). Auth mode `provider` is allowed only under a function adapter: there this step instead requires the platform's per-request caller identity, failing with the same `401`; see [`startup-v2.md`](startup-v2.md) §7. Selects `{Interface}`'s per-interface token if registered, else the server's shared fallback token if configured (comparing against a constant-time dummy value when neither is configured). Missing or invalid credentials yield the identical `401` `unauthenticated` on known and unknown interfaces (an unauthenticated caller learns no names); a valid shared fallback token passes Step 2 and, on a ready server (Step 3), reaches Step 4 (`404` `unknown-interface`) for an unknown interface. |
| 3 | **Readiness / drain** | No | `503` `unavailable` | Server starting or draining; response body names no interfaces or methods. |
| 4 | **Interface and method** (`/{Interface}/{method}`) | No | `404` `unknown-interface` / `unknown-method` | Unknown `{Interface}` yields `unknown-interface`; unknown `{method}` on a registered `{Interface}` yields `unknown-method`. |
| 5 | **Interface version** (`X-Caravan-Rpc-Interface`) | No | `400` `interface-mismatch` | Undescribed provider: must equal `<Interface>` bare (rejects missing header, wrong `<Interface>`, or any `@<version>` suffix). Described provider at `M.n.p`: must equal `<Interface>@<M.k.q>` with same `<Interface>`, same major `M`, and `k <= n`; the patch is ignored. The version is three components of ASCII digits, no leading zero on a component of more than one digit, each at most `9007199254740991` ([`interface.md`](interface.md) §8); any other suffix is a mismatch. Every refusal by a described provider, a missing header included, names the provider's identity `<Interface>@<M.n.p>` in `error.message` exactly once, as a token (not preceded or followed by a letter, a digit, `@`, `.`, `_`, `-` or `+`), and does not repeat the caller's full header value as a token of its own (the caller's version alone may appear). |
| 6 | **Body size and envelope** | Yes (bounded) | `413` `payload-too-large` / `400` `bad-request` | Check the body size first. A body larger than `max_body_bytes` (default `4 MiB`) yields `413` `payload-too-large` even with an invalid `Content-Type`. For a body within the limit, an invalid `Content-Type`, invalid UTF-8/JSON, more than 256 levels of nesting anywhere, non-object root, repeated or unknown top-level key, or non-object `"args"` yields `400` `bad-request`. |
| 7 | **Arguments** (`args` map) | Already read | `400` `bad-argument` | Unknown parameter, missing required parameter, wrong type, `null` for non-nullable parameter, integer outside `±(2^53 − 1)`, non-finite number, invalid padded base64 for `bytes`, a name given twice or an unpaired surrogate anywhere inside `"args"` (§3), or invalid struct/enum field. Absent optional parameter takes its default. |
| 8 | **The call** | — | `200` (`ok: true` / `ok: false`) or `500` `internal` | Invokes implementation with W3C `traceparent` and `tracestate` bound in context. |

---

## 5. Client Error Mapping and Retry Policy

Clients **must not** retry any call automatically (the `POST` request body must not be replayable by the HTTP transport, including on HTTP `421`), **must not** follow HTTP `3xx` redirects automatically, **must not** fall back locally on a remote failure, and **must not** construct a declared or `remote` error from any non-`200` response. Every call makes at most one outbound HTTP request. The default client timeout is `30s` (overridable per call or per client).

On HTTP `200`, clients must verify unambiguous Wire 2 response headers:
- Exactly one `X-Caravan-Rpc-Version` header field whose value, after trimming leading and trailing HTTP optional whitespace (`SP` `0x20` and `HTAB` `0x09` only), equals `"2"`.
- Exactly one `Content-Type` header field whose media type is `application/json` (ASCII case-insensitive only; Unicode case-folding such as U+017F `ſ` is rejected), optionally followed by `; name=value` parameters under RFC 9110 §5.6.6 (`SP`/`HTAB` allowed at the field boundaries and around `;`, no whitespace around `=`, `name` an HTTP token, `value` an HTTP token or HTTP quoted-string accepting RFC 9110 §5.6.4 `obs-text` bytes `0x80–0xFF` including UTF-8 bytes, and no parameter name repeated ignoring ASCII case).
- Duplicate or conflicting header fields are rejected.

And a strict JSON object envelope:
- `"ok"` must be present and must be a JSON boolean (`true` or `false`, never `null`, a number, or a string).
- When `"ok"` is `true`, `"result"` must be present and no extra top-level keys are allowed.
- When `"ok"` is `false`, `"error"` must be a JSON object containing a non-empty string `"code"`, a string `"message"`, an optional `"details"` value, and no unknown keys.
- The body must follow the rules of §3, "JSON text" (including finite IEEE-754 numbers), inside `"result"` and `"details"` too.
- Any violation on HTTP `200` maps to `transport`, never `remote`.

On any HTTP status other than `200` (including `2xx != 200`, `3xx`, `4xx`, and `5xx`):
- **Status sets category:** `401` maps to `auth`, `400`/`404`/`413` map to `contract`, and every other non-`200` status maps to `transport`, retaining the actual HTTP status. Never synthesize `"unauthenticated"` at `401` when the body does not supply a code.
- **Headers, transfer, and whole envelope set `code` and `message`:** A caller extracts `error.code` and `error.message` verbatim (including an empty `""` `error.message` or a whitespace-only non-empty `error.code`, without adding display context to the wire message) **only** when the response carries both unambiguous Wire 2 response headers under the HTTP `200` header rule above, the HTTP body transfer completes without truncation or short read, and the complete body is a valid §3 Wire 2 error envelope (`ok: false`, exact outer keys `{"ok", "error"}`, exact inner keys subset of `{"code", "message", "details"}`, non-empty string `"code"`, string `"message"`, finite IEEE-754 numbers).
- **Truncated / short-transfer non-`200` body:** If reading the body fails after non-`200` response headers arrive (for example EOF or reset before declared `Content-Length`, even when the received prefix is syntactically complete JSON) and the client deadline has not expired, preserve the known HTTP status and its status-determined category with `code: ""` and never parse partial bytes.
- **Fallback diagnostic:** Whenever headers, transfer, or envelope validation fails on a non-`200` response, set `code: ""` and use a bounded diagnostic whose final message is at most `512` characters (dropping invalid UTF-8 without U+FFFD replacement). Display context (URL, method, or HTTP status prefix) must be kept separate from the wire message and must not push a fallback diagnostic past `512` characters.

| Client observes | Error category | Retried automatically? |
|---|---|---|
| `200`, `ok: true` with `"result"` | None (returns decoded result) | — |
| `200`, `ok: false` with valid `"error"` | `remote` (`code`, `message`, optional `details`) | Never |
| `401` | `auth` (`status: 401`, `code` from valid envelope else `""`, `message`) | Never |
| `400`, `404`, `413` | `contract` (`status`, `code` from valid envelope else `""`, `message`) | Never |
| Any other non-`200` (`2xx != 200`, `3xx`, `421`, other `4xx`, `5xx`), connection refused, timeout, malformed `200` JSON, missing/conflicting `200` headers, or invalid `200` envelope | `transport` (`status` if HTTP else `0`, `code` from valid non-`200` envelope else `""`, `message`) | Never |

---

## 6. Conformance Reference Interface (`Conformance`)

The conformance kit tests servers and clients against the undescribed interface `Conformance` (`X-Caravan-Rpc-Interface: Conformance`):

1. `ping() -> null`
2. `echo_scalars(s: string, n: integer, f: number, flag: boolean, maybe: string | null) -> EchoScalars`
   - All 5 parameters are required (`maybe` is nullable without a default).
   - `EchoScalars`: `{"s": string, "n": integer, "f": number, "flag": boolean, "maybe": string | null}`.
3. `echo_optional(req: string, label: string = "default", tag: string | null = null, count: integer = 7) -> EchoOptional`
   - `req` required non-nullable; `label` optional non-nullable; `tag` optional nullable; `count` optional non-nullable.
   - `EchoOptional`: `{"req": string, "label": string, "tag": string | null, "count": integer}`.
4. `echo_bytes(data: bytes) -> bytes`
5. `echo_collections(items: list<string>, counts: map<string, integer>, mode: Mode, record: BinaryRecord) -> EchoCollections`
   - `Mode`: `"fast" | "safe"`.
   - `BinaryRecord`: `{"name": string, "payload": bytes, "note": string | null}` (`note` optional, defaults `null`).
   - `EchoCollections`: `{"items": list<string>, "counts": map<string, integer>, "mode": Mode, "record": BinaryRecord}`.
6. `fail_logical(code: string, message: string, with_details: boolean = false) -> string`
   - Returns a logical error with HTTP `200` `ok: false`, `error.code = code`, `error.message = message`, and when `with_details` is `true`, `error.details = {"field": "amount", "retryable": false}` (omitted when `false`). If the implementation supplies an empty code, the server returns `500 internal`.
7. `async_echo(text: string, delay_ms: integer = 0) -> string`
   - Waits `delay_ms` milliseconds and returns `text`.
8. `echo_trace(forward: boolean = false, text: string = "") -> TraceReport`
   - Reads ambient `traceparent` and `tracestate` (`""` when absent).
   - When `forward` is `false`: returns `{"traceparent": ..., "tracestate": ..., "forwarded": null}`.
   - When `forward` is `true`: invokes `echo_trace(forward=false, text=text)` on the server's configured downstream `Conformance` peer and returns `{"traceparent": ..., "tracestate": ..., "forwarded": {"traceparent": ..., "tracestate": ..., "text": text}}`.

The bare suite (`vectors/wire-v2.json`) stays the reference for an undescribed provider and caller.

### Described `Conformance`

Beside it, the kit publishes `Conformance` as three interface descriptions ([`interface.md`](interface.md)) in `conformance/testdata/descriptions/`, for the described run (§7):

| File | Content |
|---|---|
| `conformance-1.1.0.interface.json` | The interface above without `fail_logical`'s `with_details`, and with no declared error |
| `conformance-1.2.0.interface.json` | The interface above. `fail_logical` declares `CardDeclined`, with details `CardDeclinedDetails` `{"field": string, "retryable": boolean}` (what `with_details = true` answers), and `LimitExceeded`, with no details type |
| `conformance-1.3.0.interface.json` | `1.2.0` with `async_echo` gaining `suffix: string = ""` at the end |

Each step from one version to the next is a change [`interface.md`](interface.md) §9 allows in a minor version. Nothing on the wire changes between them: `fail_logical` answers any code it is given. A described provider is at `1.2.0`; the `1.1.0` caller is the older caller it serves, and the `1.3.0` caller the newer caller it refuses. When described, the provider's own onward `echo_trace` call sends the provider's identity, `Conformance@1.2.0`.

---

## 7. Conformance Vector Suite Schema & External Client Driver Protocol

### Vector suite schema (`vectors/wire-v2.json`)

A conformance vector suite is a JSON object with no unknown fields:

- `format` (string, required): `"build.caravanserai.rpc.vectors"`.
- `wireVersion` (integer, required): `2`.
- `sharedToken` (string, required): default bearer token used by vectors without a per-vector `token` (may be `""` when explicitly present, but may not be omitted or `null`).
- `maxBodyBytes` (integer, required, `> 0`): body limit configured on servers under test during conformance runs (for example `65536`).
- `vectors` (non-empty array, required): ordered list of vector objects, each with a unique non-empty `id`, non-empty `description`, `expect` object with `outcome` (`"ok"` or `"error"`), and `kind` equal to one of:
  - `"health"`: raw readiness probe (`http_method`, `path`, `expect.status > 0`, `expect.outcome`; `"error"` also requires non-empty `expect.code`). Ready `200` requires `{"ok": true}`; `503` requires `{"ok": false, "error": {"code": "unavailable", "message": "..."}}`.
  - `"server-raw"`: raw HTTP request sent directly by the runner to a server under test (`http_method`, `path`, optional `headers`, optional request body, `expect.status > 0`). When `expect.outcome` is `"ok"`, `expect.status` must be `200` and the response must carry `Content-Type: application/json`, `X-Caravan-Rpc-Version: 2`, and a strict `{"ok": true, "result": <value>}` envelope (compared against `expect.result` when provided). When `expect.outcome` is `"error"`, `expect.code` is required and the response must carry a strict `{"ok": false, "error": {"code", "message", ...}}` envelope.
    A request body defaults to empty. Select at most one of the following fields. Each requires a non-null value.
    - `raw_body` supplies literal UTF-8 text. Optional integer `pad_body_to_bytes` appends ASCII spaces up to the specified total byte length, which must be at least the UTF-8 byte length of `raw_body`.
    - `raw_body_base64` supplies the exact request bytes encoded using the standard padded base64 form in §3.
    - `repeat_body_bytes` is a nonnegative integer. A positive value `N` builds the JSON envelope `{"args":{"pad":"..."}}` with exactly `N` ASCII `a` bytes as the value of `pad`. A value of zero sends an empty body.
  - `"call"`: typed RPC invocation on `Conformance` (`method`, required JSON object `args`, optional `omit_args`, optional `token`, optional `timeout_ms`, optional `trace`, optional `requires_forward_peer: true` for 2-hop trace forwarding, optional `peer_fault`, and `expect`). When `expect.outcome` is `"ok"`, `expect.result` is required (may be `null`). When `expect.outcome` is `"error"`, `expect.category` is required (`"remote"`, `"contract"`, `"auth"`, or `"transport"`), `"remote"` requires non-empty non-whitespace `expect.code`, and on `"auth"`/`"contract"`/`"transport"` `expect.code` is tri-state: omitted skips code comparison, `""` requires `got.code == ""`, any non-empty string (including whitespace-only) requires exact match, and `null` is invalid. Similarly `expect.message` is tri-state: omitted skips message comparison, any string (including `""`) requires exact match, and `null` is invalid. Optional `expect.details` asserts exact JSON equality when non-null or asserts that `error.details` is omitted on the wire (and omitted or `null` in driver JSONL output) when set to `null`, and optional `expect.timeout: true` (valid only with `category: "transport"`, `timeout_ms > 0`, and no `expect.status`) asserts a client-side deadline expiry with no completed HTTP response.
- `peer_fault` (optional, on `"call"` vectors only): scripted reference-peer behavior for client-driver testing; `type` is one of `"http_error"`, `"malformed_json"`, `"raw_response"`, `"redirect"`, or `"hang_ms"`.
  A `raw_response` sends `raw_body` (or exact bytes decoded from standard padded base64 `raw_body_base64`, mutually exclusive with `raw_body`) with both Wire 2 headers by default. Its optional `omit_headers` array lists which of `Content-Type` and `X-Caravan-Rpc-Version` to leave out; optional `headers` (`[{"name": ..., "value": ...}]`, restricted to `Content-Type` and `X-Caravan-Rpc-Version` and mutually exclusive with `omit_headers` for the same header) overrides those headers with exact ordered wire values (including conflicting repeated headers); optional `location` (on `3xx` `raw_response` as well as `redirect`) sets the `Location` header, expanding `{redirect_url}` to a live recorded redirect target that must receive `0` requests; optional `declared_content_length` (integer strictly greater than the body byte length) writes a short HTTP transfer with that `Content-Length` and closes the connection after sending the body bytes.

Suites that are empty, omit required fields, carry an unsupported `format` or `wireVersion`, contain duplicate `id`s, contain unknown fields, or use an unrecognized `kind` are rejected.

### External client driver invocation

```text
<driver> --target-url <http://127.0.0.1:PORT> --vectors <path/to/wire-v2.json> [--skip-faults] [--skip-forward]
```

### Behavior

1. Read the vector file at `--vectors` (JSON with top-level `"sharedToken"` and `"vectors": [...]`).
2. Iterate in file order over every entry with `"kind": "call"`:
   - Skip entries where `"peer_fault"` is non-null if `--skip-faults` is set.
   - Skip entries where `"requires_forward_peer"` is `true` if `--skip-forward` is set.
   - Configure the client under test with `--target-url`, bearer token (`vector.token` if set, else suite `"sharedToken"`), and timeout (`vector.timeout_ms` if > 0, else default `30000` ms).
   - If `vector.trace` is present, bind `traceparent` and `tracestate` in the client's ambient trace context for the call.
   - Invoke the typed `Conformance` method named in `vector.method` using `vector.args`, omitting any optional parameter listed in `vector.omit_args`.
3. Write **one single-line JSON object** (JSONL, terminated by `\n`) to `stdout` per executed vector, under the rules of §3, "JSON text", with exact lower-case member names and no unknown keys (`null` is forbidden for `"id"`, `"outcome"`, `"category"`, `"status"`, `"code"`, `"message"`, and `"declared"`):
   - On success (exact keys `{"id", "outcome", "result"}`; `"result"` required even when `null`):
     ```json
     {"id":"<vector-id>","outcome":"ok","result":<json-value>}
     ```
   - On error (required keys `{"id", "outcome", "category", "status", "code", "message"}` — `"status"` integer required even when `0`, `"code"` and `"message"` strings required even when `""` — plus optional `"details"` (omitted or `null` outside `"remote"`) and optional boolean `"declared"` on `"remote"` only):
     ```json
     {"id":"<vector-id>","outcome":"error","category":"remote|contract|auth|transport","status":<http-status-or-0>,"code":"<error-code-or-empty>","message":"<string>","details":<json-value-or-null>}
     ```
4. Exit `0` after printing all executed vectors (even when individual vectors returned expected errors). Exit non-zero only on driver crash or invalid CLI/file input.

The runner verifies both every recorded HTTP request received by the reference peer (exact path, headers, token, named arguments, base64 encoding, trace propagation, and request count `== 1` confirming zero retries) and every JSONL outcome line printed by the driver.

### Described run

The described run is selected by giving the runner the provider's description; without it, every mode runs the bare suite exactly as above.

```text
runner --vectors <wire-v2.json> --versions <versions.json> --description <provider.interface.json>
       [--caller-description <caller.interface.json>] [--typed-caller] [--peer-description <other.interface.json>]
       (--self-test | --server-url <url> | --server-cmd <cmd> | --client-cmd <cmd> | --pair <c:cmd=s:cmd>)
```

- Where the bare run sends and expects `X-Caravan-Rpc-Interface: Conformance`, the described run sends and expects the identity: the provider's (`--description`) on the runner's own requests and on the provider's onward `echo_trace` request, the caller's (`--caller-description`, by default the provider's) on the requests of the driver under test. The runner checks each caller's actual header where it is recorded, hop by hop. Every `interface-mismatch` answer must name the provider's identity as Step 5 (§4) states.
- The bare suite runs unchanged, except the one vector whose outcome differs for a described provider (`raw-step5-interface-version-suffix-on-undescribed-beats-body`: a `1.0.0` caller is served there), which a case of `versions.json` restates.
- `--client-cmd` and `--pair` run the call set of the caller's version; `--self-test` runs every call set with the reference Go client; `--server-url`, `--server-cmd` and `--self-test` also run the described provider cases.
- `--peer-description` starts the kit's own Go peers from another description than `--description`. It exists to show that the run fails when a provider answers with a wrong identity although status and code match; no other use needs it.
- Without `--description`, an explicitly given `--versions` adds its bare cases to `--self-test`, `--server-url` and `--server-cmd`: a bare provider refuses every `@` header.

`vectors/versions.json` holds, as data, what the described run needs beyond `wire-v2.json`. It is a JSON object with no unknown fields and no `null` outside argument, result and details values:

- `format` (`"build.caravanserai.rpc.versions"`), `wireVersion` (`2`), `interface` (`"Conformance"`), `provider` (the provider version the cases are written for, `"1.2.0"`).
- `described` and `bare`: requests the runner sends itself, to a described and to a bare provider. Each has `id`, `description`, `method`, an optional `header` (absent: no `X-Caravan-Rpc-Interface` is sent), exactly one of `args` (sent as `{"args": ...}`) and `repeat_body_bytes` (as in §7), an optional `replaces` (the bare-suite vector it stands for, `described` only), and `expect` with `outcome`, `status`, and `result` (`ok`) or `code`, optional `message` and optional `details` (`null`: the answer has no `details` key). They cover the served versions (`@1.1.0`, `@1.2.0`, `@1.2.7`, the bound `@1.2.9007199254740991`), each refusal (newer minor, other major, missing, bare, wrong name, each version-grammar violation, `@1.2.9007199254740992`, a header that is one whole word of the prose of a refusal such as `serves`, `provider` or `M.n.p`), the order of Step 5 before Step 6 (an oversized body with a mismatched header answers `400`, not `413`), presence on the provider side (`echo_scalars.maybe` sent as `null` is served and left out is `400 bad-argument`; `record.note` sent as `null` and left out are both served), and the older caller's `fail_logical`, answered with no `details` key.
- `callers`: one call set per caller version, kept apart. Each has `caller`, `description`, `hops` (`request`: the caller's identity on its own request; `onward`: the provider's identity on its onward `echo_trace` request), `refs` (call vectors of `wire-v2.json`, by id, run as this caller) and `vectors` (call vectors in the shape of §7). The `1.2.0` set refers to every call vector of the bare suite; the `1.1.0` set only to the calls a `1.1.0` build can make (no `with_details`); the `1.3.0` set calls methods `1.2.0` has and is refused `400 interface-mismatch`.
- A call vector of `versions.json` may carry two members a driver never sees: `declared` (on a remote error: `true` when a caller built from its description receives the declared error, `false` for the generic remote error, [`interface.md`](interface.md) §6) and `typed_caller: true` (the expected outcome needs a caller that decodes results by its description).

The runner gives a driver its call set as a file in the format of `wire-v2.json` (the two members above removed), through `--vectors`. The driver protocol gains two optional parts, used only in the described run:

- **`--description <file>`** tells an SDK-free driver which description it speaks for: it sends `<name>@<version>` read from the file and needs nothing else from it. A driver built from its description has its identity built in and takes no such flag.
- **`"declared"`** on an error outcome line with `"category": "remote"`: `true` when the caller received the declared error, `false` for the generic remote error. Only a driver built from its description writes it.

```json
{"id":"<vector-id>","outcome":"error","category":"remote","status":200,"code":"<code>","message":"<string>","details":<json-value-or-null>,"declared":true}
```

With `--typed-caller`, the runner runs the calls marked `typed_caller` and asserts `declared` wherever a vector states it. Without it (an SDK-free driver), those calls are left out and `declared` is not asserted. **No published caller runs these yet:** the call `described-result-required-nullable-absent` (a result missing the required nullable `EchoScalars.maybe` is a decoding failure, `transport`, status `200`) and the `declared` expectation of every declared-error call (`CardDeclined` with details: declared; without details or with details that do not decode: generic; `LimitExceeded` without details: declared, message kept; with details: generic with the raw details; an undeclared code, and a declared code answered by a method that does not list it: generic; every one of them generic for the `1.1.0` caller). Their codes, messages, details and results are asserted for every caller now. In the described run an omittable struct field (one not in `required`) compares equal left out and `null`, at any depth: in results, by the provider's description, and in the recorded arguments of a caller's request, by the caller's description. A required field left out, nullable or not, still fails, and an argument listed in `omit_args` must still be absent from the request.

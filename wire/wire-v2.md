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
| `X-Caravan-Rpc-Interface` | Yes | `<Interface>` bare when no committed interface description exists, or `<Interface>@<M.n.p>` when built against a semantic-versioned interface description. |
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
| `string` | JSON string | Valid UTF-8 string. |
| `bytes` | JSON string | RFC 4648 §4 standard base64 (`+`, `/`) **with `=` padding**, no whitespace or newlines, no URL-safe `-_`, and zeroed trailing pad bits. Applies both top-level and inside nested structs, lists, and maps. |
| `list<T>` | JSON array | Each element validated as `T`. |
| `map<string, T>` | JSON object | String keys; each value validated as `T`. |
| `struct` | JSON object | Field names match `^[a-z][a-z0-9_]*$`. |
| `enum` | JSON string | Must match a declared enum member. |

**Optional vs. nullable parameters:**

- An **optional** parameter has a default value and may be omitted from `"args"`; when omitted, the server substitutes its default. Passing `null` for a non-nullable optional parameter is `400 bad-argument`.
- A **nullable** parameter without a default **must** be present in `"args"` (its value may be `null`). Omitting a required nullable parameter is `400 bad-argument`.
- A parameter may be both optional and nullable (`default: null`).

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

| HTTP status | `error.code` | Meaning |
|---:|---|---|
| `400` | `unsupported-version` | Missing or unsupported `X-Caravan-Rpc-Version` header. |
| `400` | `interface-mismatch` | Missing, mismatched, or incompatible `X-Caravan-Rpc-Interface` header. |
| `400` | `bad-request` | Invalid `Content-Type`, malformed UTF-8/JSON, non-object root, unknown top-level key, or non-object `"args"`. |
| `400` | `bad-argument` | Unknown parameter, missing required parameter, wrong type, `null` for non-nullable parameter, integer outside `±(2^53 − 1)`, invalid base64, or invalid enum/struct field. |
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
| 5 | **Interface version** (`X-Caravan-Rpc-Interface`) | No | `400` `interface-mismatch` | Undescribed provider: must equal `<Interface>` bare (rejects missing header, wrong `<Interface>`, or any `@<version>` suffix). Described provider at `M.n.p`: must equal `<Interface>@<M.k.q>` with same `<Interface>`, same major `M`, and `k <= n` (naming provider version on mismatch). |
| 6 | **Body size and envelope** | Yes (bounded) | `413` `payload-too-large` / `400` `bad-request` | Check the body size first. A body larger than `max_body_bytes` (default `4 MiB`) yields `413` `payload-too-large` even with an invalid `Content-Type`. For a body within the limit, an invalid `Content-Type`, invalid UTF-8/JSON, non-object root, unknown top-level key, or non-object `"args"` yields `400` `bad-request`. |
| 7 | **Arguments** (`args` map) | Already read | `400` `bad-argument` | Unknown parameter, missing required parameter, wrong type, `null` for non-nullable parameter, integer outside `±(2^53 − 1)`, non-finite number, invalid padded base64 for `bytes`, or invalid struct/enum field. Absent optional parameter takes its default. |
| 8 | **The call** | — | `200` (`ok: true` / `ok: false`) or `500` `internal` | Invokes implementation with W3C `traceparent` and `tracestate` bound in context. |

---

## 5. Client Error Mapping and Retry Policy

Clients **must not** retry any call automatically, and **must not** follow HTTP `3xx` redirects automatically (a `3xx` response must terminate the call after a single outbound request and map to `transport`, never replaying or converting the `POST`). The default client timeout is `30s` (overridable per call or per client).

On HTTP `200`, clients must verify `Content-Type` media type `application/json`, `X-Caravan-Rpc-Version: 2`, and a strict JSON object envelope:
- `"ok"` must be present and must be a JSON boolean (`true` or `false`, never `null`, a number, or a string).
- When `"ok"` is `true`, `"result"` must be present and no extra top-level keys are allowed.
- When `"ok"` is `false`, `"error"` must be a JSON object containing a non-empty string `"code"`, a string `"message"`, an optional `"details"` value, and no unknown keys.
- Any violation on HTTP `200` maps to `transport`, never `remote`.

| Client observes | Error category | Retried automatically? |
|---|---|---|
| `200`, `ok: true` with `"result"` | None (returns decoded result) | — |
| `200`, `ok: false` with valid `"error"` | `remote` (`code`, `message`, optional `details`) | Never |
| `401` | `auth` (`status: 401`, `code`, `message`) | Never |
| `400`, `404`, `413` | `contract` (`status`, `code`, `message`) | Never |
| `3xx`, `5xx`, connection refused, timeout, malformed `200` JSON, missing `200` headers, or invalid `200` envelope | `transport` (`status` if HTTP, `code`, `message`) | Never |

On `400`, `401`, `404`, or `413`, the HTTP status determines the category even if the response body cannot be parsed.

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
  - `"call"`: typed RPC invocation on `Conformance` (`method`, required JSON object `args`, optional `omit_args`, optional `token`, optional `timeout_ms`, optional `trace`, optional `requires_forward_peer: true` for 2-hop trace forwarding, optional `peer_fault`, and `expect`). When `expect.outcome` is `"ok"`, `expect.result` is required (may be `null`). When `expect.outcome` is `"error"`, `expect.category` is required (`"remote"`, `"contract"`, `"auth"`, or `"transport"`), `"remote"` requires non-empty `expect.code`, optional `expect.details` asserts exact JSON equality when non-null or asserts that `error.details` is omitted on the wire (and omitted or `null` in driver JSONL output) when set to `null`, and optional `expect.timeout: true` (valid only with `category: "transport"`, `timeout_ms > 0`, and no `expect.status`) asserts a client-side deadline expiry with no completed HTTP response.
- `peer_fault` (optional, on `"call"` vectors only): scripted reference-peer behavior for client-driver testing; `type` is one of `"http_error"`, `"malformed_json"`, `"raw_response"`, `"redirect"`, or `"hang_ms"`.
  A `raw_response` sends `raw_body` with both Wire 2 headers by default. Its optional `omit_headers` array lists which of `Content-Type` and `X-Caravan-Rpc-Version` to leave out.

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
3. Write **one single-line JSON object** (JSONL, terminated by `\n`) to `stdout` per executed vector:
   - On success:
     ```json
     {"id":"<vector-id>","outcome":"ok","result":<json-value>}
     ```
   - On error:
     ```json
     {"id":"<vector-id>","outcome":"error","category":"remote|contract|auth|transport","status":<http-status-or-0>,"code":"<error-code-or-empty>","message":"<string>","details":<json-value-or-null>}
     ```
4. Exit `0` after printing all executed vectors (even when individual vectors returned expected errors). Exit non-zero only on driver crash or invalid CLI/file input.

The runner verifies both every recorded HTTP request received by the reference peer (exact path, headers, token, named arguments, base64 encoding, trace propagation, and request count `== 1` confirming zero retries) and every JSONL outcome line printed by the driver.

// The dispatcher against the published vectors: every `health` and `server-raw`
// vector of the bare suite and every `described` case, sent as a `Request` to
// the `fetch` handler of a dispatcher that serves the provider of
// `provider/`, with no socket in between.
//
//     node --test dispatch.test.ts
//
// The SDK is the built one in ../../../rpc/typescript/dist, the copy the
// generated module loads: a second copy would not know the wagon.

import assert from "node:assert/strict";
import { createHash, timingSafeEqual } from "node:crypto";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { currentTraceContext, withTraceContext } from "caravan-rpc";
import { createDispatcher, fetchHandler } from "../../../rpc/typescript/dist/dispatch.js";
import { type Case, selectCases } from "./cases.ts";
import { Conformance } from "./provider/conformance-1.2.0.caravan.ts";
import { conformanceProvider } from "./provider/provider.ts";
import { faults, readDescription } from "./response.ts";

const HERE = dirname(fileURLToPath(import.meta.url));
const DESCRIPTION = join(HERE, "provider", "conformance-1.2.0.interface.json");

const selection = selectCases(DESCRIPTION);
const description = readDescription(DESCRIPTION);
const { provider } = selection;

// Equal-length digests: timingSafeEqual compares only buffers of one length.
const digest = (bytes: Uint8Array): Uint8Array => createHash("sha256").update(bytes).digest();

const handler = fetchHandler(
  createDispatcher({
    interfaces: [{ wagon: Conformance }],
    auth: "bearer",
    sharedToken: selection.token,
    maxBodyBytes: selection.maxBodyBytes,
    ready: () => true,
    provider: () =>
      conformanceProvider({
        echoTrace: () => Promise.reject(new Error("the dispatcher's cases name no downstream")),
      }),
    equal: (a, b) => timingSafeEqual(digest(a), digest(b)),
    trace: { current: currentTraceContext, run: withTraceContext },
    report() {},
  }),
);

// A header value reaches a server as the bytes the client sent, read one to a character;
// a `Headers` takes nothing wider, so a UTF-8 value is given in that form.
const asReceived = (value: string): string => Buffer.from(value, "utf8").toString("latin1");

function requestOf(subject: Case): Request {
  const headers = new Headers();
  for (const [name, value] of subject.headers) headers.append(name, asReceived(value));
  return new Request(`http://provider.test${subject.path}`, {
    method: subject.method,
    headers,
    ...(subject.method === "GET" ? {} : { body: subject.body }),
  });
}

const ran: string[] = [];
for (const subject of selection.cases) {
  test(`${subject.source} ${subject.id}`, async () => {
    ran.push(subject.id);
    const found = await faults(subject, await handler(requestOf(subject)), description, provider);
    assert.deepEqual(found, [], `${subject.id}\n${found.join("\n")}`);
  });
}

test("the cases are the vectors' and each runs once", () => {
  const count = (source: Case["source"]): number => selection.cases.filter((c) => c.source === source).length;
  assert.equal(provider.identity, "Conformance@1.2.0");
  assert.equal(selection.rawVectors, 78);
  assert.deepEqual(selection.replaced, ["raw-step5-interface-version-suffix-on-undescribed-beats-body"]);
  assert.equal(count("raw"), 77);
  assert.equal(count("health"), 1);
  assert.equal(count("described"), 50);

  const ids = selection.cases.map((c) => c.id);
  assert.equal(new Set(ids).size, ids.length, "an id is selected twice");
  assert.ok(!ids.includes(selection.replaced[0]!), "a replaced vector is selected");
  assert.deepEqual([...ran].sort(), [...ids].sort(), "the ids run are not the ids selected");
});

test("a dispatcher refusal must obey the JSON rules even when the vector checks only its code", async () => {
  const subject = selection.cases.find((c) => c.id === "raw-json-name-twice-argument")!;
  const headers = { "content-type": "application/json", "x-caravan-rpc-version": "2" };
  const check = (details: string) => faults(subject, new Response(
    `{"ok":false,"error":{"code":"bad-argument","message":"invalid","details":${details}}}`, { status: 400, headers },
  ), description, provider);
  const nested = (n: number) => "[".repeat(n) + "0" + "]".repeat(n);
  assert.deepEqual(await check(nested(254)), []);
  const accepted: string[] = [];
  for (const details of [nested(255), '{"a":1,"\\u0061":2}', '"\\ud800"']) {
    if ((await check(details)).length === 0) accepted.push(details.slice(0, 30));
  }
  assert.deepEqual(accepted, []);
});

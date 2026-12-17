// Loaded before an application with `node --import`, which leaves the
// application as it is: writes one line to the file TOPOLOGY_EVENTS names for
// each HTTP request this process sends or receives, from the events Node
// publishes about its own HTTP code.

import { subscribe } from "node:diagnostics_channel";
import { appendFileSync } from "node:fs";
import type { ClientRequest, IncomingMessage } from "node:http";

/** A request a process sent or received, and the `traceparent` it carried. */
export interface HttpEvent {
  readonly pid: number;
  readonly kind: "sent" | "received";
  readonly traceparent: string;
}

const file = process.env["TOPOLOGY_EVENTS"];
if (file === undefined) throw new Error("observe.ts: TOPOLOGY_EVENTS names no file");

function write(kind: HttpEvent["kind"], traceparent: unknown): void {
  const event: HttpEvent = { pid: process.pid, kind, traceparent: String(traceparent ?? "") };
  appendFileSync(file!, `${JSON.stringify(event)}\n`);
}

// What fetch sends. Its headers are a flat list: a name, its value, the next name.
subscribe("undici:request:create", (message) => {
  const { headers } = (message as { readonly request: { readonly headers: readonly string[] } }).request;
  write("sent", headers[headers.indexOf("traceparent") + 1 || headers.length]);
});
// What node:http and node:https send.
subscribe("http.client.request.start", (message) => write("sent", (message as { readonly request: ClientRequest }).request.getHeader("traceparent")));
subscribe("http.server.request.start", (message) => write("received", (message as { readonly request: IncomingMessage }).request.headers["traceparent"]));

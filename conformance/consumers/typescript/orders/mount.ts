// The Billing service inside an HTTP server that has routes of its own. The
// server, its port and its shutdown are the application's.

import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { mount, provide } from "caravan-rpc";
import { Billing } from "./billing.caravan.js";
import { billing } from "./billing.js";

provide(Billing, billing);
const caravan = mount([Billing]);

function listener(request: IncomingMessage, response: ServerResponse): void {
  if (caravan.node(request, response)) return;
  const known = request.url === "/about";
  response.writeHead(known ? 200 : 404, { "Content-Type": "text/plain" });
  response.end(known ? "the Billing service\n" : "no such route\n");
}

const server = createServer(listener).on("checkContinue", listener);
server.listen(Number(process.env.PORT ?? 8080));

// Refuse new calls, finish those that have begun, and end.
process.once("SIGTERM", () => {
  caravan.drain();
  server.close();
});

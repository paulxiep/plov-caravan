// Pair-case caller (conformance/startup-driver.md, "Pair cases"): reaches
// Conformance the way an application does, with client(Conformance) and no
// address or token, so both come from the settings. It makes one async_echo
// call and writes one outcome line. Exit 0 once the line is written; 2 when
// the settings are unusable: no peer address, or a refusal.
//
//   node startup_caller.ts

import { client, RpcAuthError, RpcContractError, RpcRemoteError, RpcTransportError, StartupRefusal } from "caravan-rpc";
import { Conformance } from "./callers/1.2.0/conformance-1.2.0.caravan.ts";

const error = (category: string, status: number, code: string, message: string): Record<string, unknown> => ({
  outcome: "error",
  category,
  status,
  code,
  message,
});

// Only what a call can fail with is an outcome; anything else crashes.
async function call(): Promise<Record<string, unknown>> {
  try {
    return { outcome: "ok", result: await client(Conformance).asyncEcho({ text: "pong" }) };
  } catch (caught) {
    if (caught instanceof RpcAuthError) return error("auth", caught.status, caught.code, caught.message);
    if (caught instanceof RpcContractError) return error("contract", caught.status, caught.code, caught.message);
    if (caught instanceof RpcRemoteError) return error("remote", 200, caught.code, caught.message);
    if (caught instanceof RpcTransportError) return error("transport", caught.status, caught.code, caught.message);
    throw caught;
  }
}

if (!process.env["CARAVAN_RPC_PEER_CONFORMANCE"]) {
  console.error("CARAVAN_RPC_PEER_CONFORMANCE is not set");
  process.exit(2);
}
try {
  process.stdout.write(`${JSON.stringify(await call())}\n`);
} catch (caught) {
  if (!(caught instanceof StartupRefusal)) throw caught;
  console.error(caught.line);
  process.exit(2);
}

// Start-up fixture: speaks the process-driver protocol (conformance/startup-driver.md).
//
//   node startup_fixture.ts --entry run|serve|cli [args...]
//
// run:   run(main) from caravan-rpc; the role setting decides.
// serve: serve([Conformance]) in code, with no port.
// cli:   the SDK has no serve command, so the emitted argument shape
//        (--interface Conformance --impl {impl} --port N) is parsed here and
//        served in code, as a host program would.
//
// Events go to standard output as JSON lines; controls arrive on standard input
// as lines. The fixture adds no route and no setting: it only holds the
// before-ready hook, main and one provider call until released.

import { AsyncLocalStorage } from "node:async_hooks";
import { createInterface } from "node:readline";
import { parseArgs } from "node:util";
import { client, type MainControl, provide, run, serve } from "caravan-rpc";
import { announceListening, emit } from "./events.ts";
import { Conformance } from "./provider/conformance-1.2.0.caravan.ts";
import { conformanceProvider } from "./provider/provider.ts";
// Never provided: loading it is what makes the interface known to the start-up checks.
import "./startup-fixture/unprovided.caravan.ts";

// What `{impl}` in a cli case's args stands for in this SDK.
const IMPL_REF = "FixtureConformance";

// Each control is kept from its arrival until something waits for it.
const arrived = new Map<string, PromiseWithResolvers<void>>();
const slot = (name: string): PromiseWithResolvers<void> => {
  let found = arrived.get(name);
  if (found === undefined) arrived.set(name, (found = Promise.withResolvers<void>()));
  return found;
};
const control = (name: string): Promise<void> => slot(name).promise;
createInterface({ input: process.stdin }).on("line", (line) => {
  if (line.trim() !== "") slot(line.trim()).resolve();
});

// Set inside main's own call: where the implementation runs is read from here, never from settings.
const inMain = new AsyncLocalStorage<true>();
let ranInMain = false;

const reference = conformanceProvider({ echoTrace: (args) => client(Conformance).echoTrace(args) });
provide(Conformance, {
  ...reference,
  echoBytes(args) {
    if (inMain.getStore() === true) ranInMain = true;
    return reference.echoBytes(args);
  },
  async asyncEcho(args) {
    if (args.text !== "held") return reference.asyncEcho(args);
    emit("call-entered", { method: "async_echo" });
    await control("release-held");
    return args.text;
  },
});

const beforeReady = async (handle: { readonly address: string; readonly port: number }): Promise<void> => {
  announceListening(handle);
  await control("release-ready");
};

async function main({ signal }: MainControl): Promise<void> {
  emit("main-entered");
  const result = await inMain.run(true, () => client(Conformance).echoBytes({ data: new TextEncoder().encode("pong") }));
  emit("main-called", { mode: ranInMain ? "local" : "wire", result: new TextDecoder().decode(result) });
  // Ends when told to, and when the process is interrupted.
  const interrupted = new Promise<never>((_, reject) =>
    signal.aborted ? reject(signal.reason) : signal.addEventListener("abort", () => reject(signal.reason), { once: true }),
  );
  const raised = control("main-raise").then(() => {
    throw new Error("main raised as the driver asked");
  });
  await Promise.race([control("main-return"), raised, interrupted]);
}

const { values } = parseArgs({
  options: { entry: { type: "string" }, interface: { type: "string" }, impl: { type: "string" }, host: { type: "string" }, port: { type: "string" }, "max-body-bytes": { type: "string" } },
});
const number = (text: string | undefined): number | undefined => (text === undefined ? undefined : Number(text));
try {
  switch (values.entry) {
    case "run":
      await run(main, { beforeReady });
      break;
    case "serve":
      await serve([Conformance], { beforeReady });
      break;
    case "cli": {
      if (values.interface !== "Conformance" || (values.impl !== "{impl}" && values.impl !== IMPL_REF)) throw new TypeError("cli takes --interface Conformance --impl {impl}");
      const port = number(values.port);
      const maxBodyBytes = number(values["max-body-bytes"]);
      await serve([Conformance], {
        beforeReady,
        ...(values.host === undefined ? {} : { host: values.host }),
        ...(port === undefined ? {} : { port }),
        ...(maxBodyBytes === undefined ? {} : { maxBodyBytes }),
      });
      break;
    }
    default:
      console.error("usage: startup_fixture.ts --entry run|serve|cli [--interface Conformance --impl {impl} [--host H] [--port N] [--max-body-bytes N]]");
      process.exit(64);
  }
} catch (error) {
  // 2 is a refusal's, which the SDK exits with itself: a failure here is 1.
  console.error(error);
  process.exit(1);
}
process.exit(0);

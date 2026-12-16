// Conformance server for the described Conformance at 1.2.0 (wire/wire-v2.md
// section 6), served through the SDK's own serving path. Where it listens, its
// credential and its role are the start-up contract's settings; the onward
// call of echo_trace goes where CARAVAN_CONFORMANCE_DOWNSTREAM_URL says.
//
//   node server.ts

import { client, provide, serve } from "caravan-rpc";
import { announceListening } from "./events.ts";
import { Conformance } from "./provider/conformance-1.2.0.caravan.ts";
import { conformanceProvider } from "./provider/provider.ts";

const downstream = client(Conformance, {
  url: process.env["CARAVAN_CONFORMANCE_DOWNSTREAM_URL"],
  token: process.env["CARAVAN_RPC_SHARED_SECRET"],
});
provide(Conformance, conformanceProvider(downstream));
await serve([Conformance], { beforeReady: announceListening });

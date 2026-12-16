// The Orders application and the Billing service it uses, in one program.
//
// With no settings, one process does everything. The same program started twice
// is two services: one with CARAVAN_RPC_ROLE=serve:Billing, one with
// CARAVAN_RPC_PEER_BILLING set to the address of the first, both with the same
// CARAVAN_RPC_SHARED_SECRET.

import { client, provide, run } from "caravan-rpc";
import { Billing } from "./billing.caravan.js";
import { billing } from "./billing.js";
import { startOrders } from "./orders.js";

provide(Billing, billing);
await run(() => startOrders(client(Billing)));

// The Orders application in a project of its own, which holds no Billing code:
// its module was generated with --caller, and CARAVAN_RPC_PEER_BILLING says
// where Billing is.

import { client } from "caravan-rpc";
import { Billing } from "./billing.caravan.js";
import { startOrders } from "./orders.js";

await startOrders(client(Billing));

// The Billing service in a project of its own, on PORT. Serving is stated in
// code, so no role is set.

import { provide, serve } from "caravan-rpc";
import { Billing } from "./billing.caravan.js";
import { billing } from "./billing.js";

provide(Billing, billing);
await serve([Billing]);

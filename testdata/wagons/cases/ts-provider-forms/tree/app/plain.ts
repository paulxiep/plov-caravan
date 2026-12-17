// Generated from sample.interface.json. Do not edit.
import * as $ from "caravan-rpc/generated";
const $pin = $.wagon("ts", "sample.interface.json", "Sample", "1.0.0", "sha256:5e3d9db7912eaecd3ab152b407430aea24ee04bb44da49a94f0d34c9467ee0cc");

export interface Sample {
  ping(): void;
}

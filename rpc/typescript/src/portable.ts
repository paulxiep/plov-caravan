// caravan-rpc/portable: the SDK for a host that brings its own settings and
// trace store (a worker, an edge runtime, a test). It names no Node module and
// no host type: the Web globals it uses are declared in web.ts.

export {
  type DeclaredErrorArguments,
  type RemoteErrorOptions,
  RpcAuthError,
  RpcContractError,
  RpcDeclaredError,
  RpcError,
  RpcRemoteError,
  RpcTransportError,
  StartupRefusal,
  type TransportErrorOptions,
} from "./errors.ts";
export { type ClientOptions, createRuntime, type Host, type Runtime } from "./runtime.ts";
export type { Mount } from "./serving.ts";
export type { Caller, Wagon } from "./wagon.ts";
export type { TraceContext, TraceStore } from "./wire.ts";

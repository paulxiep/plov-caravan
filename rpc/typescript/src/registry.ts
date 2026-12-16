// Providers by wagon, and the wagons the start-up checks know. A wagon is known
// once its generated module has loaded, provided or not; the list belongs to
// the package, since the module's pin is what makes it known. Providers belong
// to one runtime.

import { WagonCodec } from "./codec.ts";
import type { Registration } from "./resolve.ts";
import { pinnedWagons, wagonInternals, type WagonInternals } from "./wagon.ts";

/** A wagon or caller, with what the SDK knows of it. */
export interface KnownWagon {
  readonly value: object;
  readonly internals: WagonInternals;
  readonly codec: WagonCodec;
}

const codecs = new WeakMap<object, WagonCodec>();

/** The wagon or caller `value` is, or undefined for any other value. */
export function knownWagon(value: unknown): KnownWagon | undefined {
  const internals = wagonInternals(value);
  if (internals === undefined) return undefined;
  const wagon = value as object;
  let codec = codecs.get(wagon);
  if (codec === undefined) {
    codec = new WagonCodec(internals.description);
    codecs.set(wagon, codec);
  }
  return { value: wagon, internals, codec };
}

/** The providers of one runtime. */
export class Registry {
  private readonly providers = new Map<object, object>();

  /** Registers `provider` for `wagon`, replacing any earlier one. */
  provide(wagon: unknown, provider: unknown): void {
    const known = knownWagon(wagon);
    if (known === undefined) throw new TypeError("caravan-rpc: provide() takes the wagon a generated module exports");
    const name = known.codec.name;
    if (known.internals.caller) {
      throw new TypeError(`caravan-rpc: ${name} comes from a caller's module, which can only call; generate it without --caller to provide it`);
    }
    if ((typeof provider !== "object" && typeof provider !== "function") || provider === null) {
      throw new TypeError(`caravan-rpc: the provider of ${name} is not an object`);
    }
    for (const method of known.codec.methods.values()) {
      if (typeof (provider as Readonly<Record<string, unknown>>)[method.name] !== "function") {
        throw new TypeError(`caravan-rpc: the provider of ${name} has no method ${method.name}`);
      }
    }
    this.providers.set(known.value, provider);
  }

  /** The provider registered for `wagon` now, if any. */
  provider(wagon: object): object | undefined {
    return this.providers.get(wagon);
  }

  /** Every known wagon, as the resolver takes it. */
  registrations(): Registration[] {
    return pinnedWagons().map((wagon) => {
      const { codec } = knownWagon(wagon)!;
      return { interface: codec.name, provided: this.providers.has(wagon), version: codec.version };
    });
  }
}

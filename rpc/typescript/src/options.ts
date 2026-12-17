// The options objects of the public functions, each checked against its rules:
// a wrong type and an unknown name are the same TypeError wherever they are.

/** What one option must be: a test of its value, and how an error says it. */
export type OptionRule = readonly [fits: (value: unknown) => boolean, what: string];

export type OptionRules<Options> = { readonly [Name in keyof Options]-?: OptionRule };

/** The options given, without those that are undefined. `kind` names the object in an error: `client`, `serve`. */
export function readOptions<Options extends object>(kind: string, options: unknown, rules: OptionRules<Options>): Options {
  if (options === undefined) return {} as Options;
  if (typeof options !== "object" || options === null) throw new TypeError(`caravan-rpc: the ${kind} options are not an object`);
  const unknown = Object.keys(options).find((name) => !Object.hasOwn(rules, name));
  if (unknown !== undefined) throw new TypeError(`caravan-rpc: unknown ${kind} option ${JSON.stringify(unknown)}`);
  const given: Record<string, unknown> = {};
  for (const [name, [fits, what]] of Object.entries<OptionRule>(rules)) {
    const value = (options as Readonly<Record<string, unknown>>)[name];
    if (value === undefined) continue;
    if (!fits(value)) throw new TypeError(`caravan-rpc: the ${name} option is not ${what}`);
    given[name] = value;
  }
  return given as Options;
}

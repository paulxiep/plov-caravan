// The addresses a process setting may hold, checked by hand: the code that
// runs anywhere has no `URL` and no net module.
//
// A base address is accepted only if the Web `URL` parser reads it back as the
// same scheme, host and port, so a caller that hands it to `fetch` reaches what
// the setting says. That is why a host whose last label is a number must be an
// IPv4 address the parser accepts.

const DOTTED_OCTET = /^(?:0|[1-9][0-9]{0,2})$/;
const HEXTET = /^[0-9A-Fa-f]{1,4}$/;
const HOST = String.raw`(\[[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*\]|[A-Za-z0-9.-]+)`;
const BASE_ADDRESS = new RegExp(String.raw`^(https?)://${HOST}(?::([0-9]{1,5}))?/?$`);
const BIND_ADDRESS = new RegExp(String.raw`^${HOST}:([1-9][0-9]{0,4})$`);
const PORT = /^[1-9][0-9]{0,4}$/;

/** A decimal `1` to `65535` with no sign, space or leading zero (`PORT`); otherwise `null`. */
export function parsePort(text: string): number | null {
  if (!PORT.test(text)) return null;
  const port = Number(text);
  return port <= 65535 ? port : null;
}

function isDottedQuad(text: string): boolean {
  const octets = text.split(".");
  return octets.length === 4 && octets.every((octet) => DOTTED_OCTET.test(octet) && Number(octet) <= 255);
}

/** RFC 4291 section 2.2 text form: eight groups, `::` for one or more zero groups at most once, a dotted quad last. */
export function isIPv6(text: string): boolean {
  const halves = text.split("::");
  if (halves.length > 2) return false;
  const groups = halves.flatMap((half) => (half === "" ? [] : half.split(":")));
  const last = groups.at(-1);
  const embedded = last !== undefined && last.includes(".");
  if (embedded && (!text.endsWith(last) || text.endsWith("::"))) return false;
  const hextets = embedded ? groups.slice(0, -1) : groups;
  if (!hextets.every((group) => HEXTET.test(group))) return false;
  if (embedded && !isDottedQuad(last)) return false;
  const count = hextets.length + (embedded ? 2 : 0);
  return halves.length === 2 ? count <= 7 : count === 8;
}

// The URL standard's IPv4 number: decimal, `0x` hex, or leading-zero octal; an empty rest after the prefix is 0.
function ipv4Number(part: string): number | null {
  let radix = 10;
  let digits = part;
  if (/^0[xX]/.test(part)) {
    radix = 16;
    digits = part.slice(2);
  } else if (part.length >= 2 && part.startsWith("0")) {
    radix = 8;
    digits = part.slice(1);
  }
  if (part === "") return null;
  if (digits === "") return 0;
  const pattern = radix === 16 ? /^[0-9A-Fa-f]+$/ : radix === 8 ? /^[0-7]+$/ : /^[0-9]+$/;
  return pattern.test(digits) ? Number.parseInt(digits, radix) : null;
}

// A trailing dot is dropped unless it is the whole host.
function withoutTrailingDot(labels: readonly string[]): readonly string[] {
  return labels.length > 1 && labels.at(-1) === "" ? labels.slice(0, -1) : labels;
}

function endsInNumber(labels: readonly string[]): boolean {
  const last = withoutTrailingDot(labels).at(-1);
  return last !== undefined && last !== "" && (/^[0-9]+$/.test(last) || ipv4Number(last) !== null);
}

function ipv4Parses(labels: readonly string[]): boolean {
  const parts = withoutTrailingDot(labels);
  if (parts.length > 4) return false;
  const numbers = parts.map(ipv4Number);
  const last = numbers.at(-1);
  if (last === undefined || last === null) return false;
  const rest = numbers.slice(0, -1);
  return rest.every((n) => n !== null && n <= 255) && last < 256 ** (5 - parts.length);
}

function isDomain(host: string): boolean {
  const labels = host.split(".");
  return !endsInNumber(labels) || ipv4Parses(labels);
}

function isHost(host: string): boolean {
  return host.startsWith("[") ? isIPv6(host.slice(1, -1)) : isDomain(host);
}

/** The parts of an accepted base address; `port` is `null` when the address names none. */
export interface BaseAddress {
  readonly scheme: "http" | "https";
  readonly host: string;
  readonly port: number | null;
}

/** `http` or `https`, a host, an optional port and an optional trailing `/`, nothing else; otherwise `null`. */
export function parseBaseAddress(text: string): BaseAddress | null {
  const match = BASE_ADDRESS.exec(text);
  const scheme = match?.[1];
  const host = match?.[2];
  if (match === null || (scheme !== "http" && scheme !== "https") || host === undefined || !isHost(host)) return null;
  const digits = match[3];
  const port = digits === undefined ? null : Number(digits);
  return port !== null && (port < 1 || port > 65535) ? null : { scheme, host, port };
}

/** The host and port of `host:port` (`CARAVAN_RPC_BIND_ADDR`); an IPv6 host is bracketed and kept so. */
export function parseBindAddress(text: string): { readonly host: string; readonly port: number } | null {
  const match = BIND_ADDRESS.exec(text);
  const host = match?.[1];
  const port = parsePort(match?.[2] ?? "");
  if (host === undefined || port === null) return null;
  return host.startsWith("[") && !isIPv6(host.slice(1, -1)) ? null : { host, port };
}

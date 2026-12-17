// What a typed caller got, as the JSON a vector compares with.
// Typed values back to the vector's JSON: bytes as padded base64; struct fields of Conformance are one word, the same in code and on the wire.
// What the program got is written as it is: JSON.stringify would write NaN as null and drop an undefined, so a value
// that JSON cannot hold fails the driver, and with it the run.
export function plain(value: unknown, at = "result"): unknown {
  if (value === null || typeof value === "boolean" || typeof value === "string") return value;
  if (typeof value === "number") {
    if (!Number.isFinite(value)) throw new Error(`${at} is ${value}, which JSON cannot hold`);
    return value;
  }
  if (value instanceof Uint8Array) return Buffer.from(value).toString("base64");
  if (Array.isArray(value)) return value.map((item, i) => plain(item, `${at}[${i}]`));
  if (typeof value === "object" && Object.getPrototypeOf(value) === Object.prototype) {
    return Object.fromEntries(Object.entries(value).map(([k, v]) => [k, plain(v, `${at}.${k}`)]));
  }
  throw new Error(`${at} is ${value === undefined ? "undefined" : typeof value}, which JSON cannot hold`);
}

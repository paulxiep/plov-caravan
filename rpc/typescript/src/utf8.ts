// UTF-8 without TextDecoder or Buffer: the portable code is type-checked with
// no host library, and a reader must name the offset of the first bad byte,
// which TextDecoder does not give.

/** The offset of the first byte that is not part of well-formed UTF-8, or -1. */
export function firstInvalidUtf8(bytes: Uint8Array, start = 0, end = bytes.length): number {
  let i = start;
  while (i < end) {
    const b = bytes[i]!;
    if (b < 0x80) {
      i += 1;
      continue;
    }
    const size = sequenceSize(bytes, i, end);
    if (size === 0) return i;
    i += size;
  }
  return -1;
}

/** The length of the well-formed multi-byte sequence at `i` (Unicode Table 3-7), or 0. */
export function sequenceSize(bytes: Uint8Array, i: number, end = bytes.length): number {
  const b = bytes[i]!;
  const at = (k: number): number => (i + k < end ? bytes[i + k]! : -1);
  const cont = (k: number, lo = 0x80, hi = 0xbf): boolean => {
    const c = at(k);
    return c >= lo && c <= hi;
  };
  if (b >= 0xc2 && b <= 0xdf) return cont(1) ? 2 : 0;
  if (b === 0xe0) return cont(1, 0xa0) && cont(2) ? 3 : 0;
  if ((b >= 0xe1 && b <= 0xec) || b === 0xee || b === 0xef) return cont(1) && cont(2) ? 3 : 0;
  if (b === 0xed) return cont(1, 0x80, 0x9f) && cont(2) ? 3 : 0;
  if (b === 0xf0) return cont(1, 0x90) && cont(2) && cont(3) ? 4 : 0;
  if (b >= 0xf1 && b <= 0xf3) return cont(1) && cont(2) && cont(3) ? 4 : 0;
  if (b === 0xf4) return cont(1, 0x80, 0x8f) && cont(2) && cont(3) ? 4 : 0;
  return 0;
}

/** The text of well-formed UTF-8 bytes; check them with `firstInvalidUtf8` first. */
export function decodeUtf8(bytes: Uint8Array, start = 0, end = bytes.length): string {
  let out = "";
  let i = start;
  while (i < end) {
    const b = bytes[i]!;
    let point: number;
    if (b < 0x80) {
      // A run of ASCII, the common case, in one step (bounded: a spread has an argument limit).
      let j = i + 1;
      while (j < end && j - i < 4096 && bytes[j]! < 0x80) j += 1;
      out += String.fromCharCode(...bytes.subarray(i, j));
      i = j;
      continue;
    } else if (b < 0xe0) {
      point = ((b & 0x1f) << 6) | (bytes[i + 1]! & 0x3f);
      i += 2;
    } else if (b < 0xf0) {
      point = ((b & 0x0f) << 12) | ((bytes[i + 1]! & 0x3f) << 6) | (bytes[i + 2]! & 0x3f);
      i += 3;
    } else {
      point =
        ((b & 0x07) << 18) | ((bytes[i + 1]! & 0x3f) << 12) | ((bytes[i + 2]! & 0x3f) << 6) | (bytes[i + 3]! & 0x3f);
      i += 4;
    }
    out += String.fromCodePoint(point);
  }
  return out;
}

/** The UTF-8 bytes of `text`; a lone surrogate is written as U+FFFD, as TextEncoder writes it. */
export function encodeUtf8(text: string): Uint8Array<ArrayBuffer> {
  // At most three bytes for each UTF-16 unit; what is not used is cut off.
  const out = new Uint8Array(text.length * 3);
  let o = 0;
  for (let i = 0; i < text.length; i += 1) {
    let point = text.charCodeAt(i);
    if (point < 0x80) {
      out[o++] = point;
      continue;
    }
    if (point >= 0xd800 && point <= 0xdbff && i + 1 < text.length) {
      const low = text.charCodeAt(i + 1);
      if (low >= 0xdc00 && low <= 0xdfff) {
        point = 0x10000 + ((point - 0xd800) << 10) + (low - 0xdc00);
        i += 1;
      }
    }
    if (point >= 0xd800 && point <= 0xdfff) point = 0xfffd;
    if (point < 0x800) {
      out[o++] = 0xc0 | (point >> 6);
    } else {
      if (point < 0x10000) {
        out[o++] = 0xe0 | (point >> 12);
      } else {
        out[o++] = 0xf0 | (point >> 18);
        out[o++] = 0x80 | ((point >> 12) & 0x3f);
      }
      out[o++] = 0x80 | ((point >> 6) & 0x3f);
    }
    out[o++] = 0x80 | (point & 0x3f);
  }
  return out.slice(0, o);
}

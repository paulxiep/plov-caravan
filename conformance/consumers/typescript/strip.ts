// Makes JavaScript of TypeScript files by removing their types with Node's own
// stripTypeScriptTypes: no compiler is involved. With mjs, their imports of
// one another name .mjs files too.
//
//   node strip.ts js|mjs <output directory> <file.ts>...

import { readFileSync, writeFileSync } from "node:fs";
import { stripTypeScriptTypes } from "node:module";
import { basename, join } from "node:path";

const [extension, directory, ...files] = process.argv.slice(2);
if ((extension !== "js" && extension !== "mjs") || directory === undefined) throw new Error("usage: node strip.ts js|mjs <output directory> <file.ts>...");
for (const file of files) {
  const code = stripTypeScriptTypes(readFileSync(file, "utf8")).replace(/(from "\.\/[^"]+)\.js"/g, `$1.${extension}"`);
  writeFileSync(join(directory, `${basename(file, ".ts")}.${extension}`), code);
}

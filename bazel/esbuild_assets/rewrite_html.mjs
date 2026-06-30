#!/usr/bin/env node

import fs from "node:fs";
import path from "node:path";
import { parseArgs } from "node:util";

const tokenRe = /%%asset:([^%]+)%%/g;
const hashRe = /-[A-Z0-9]{8,}(\.[^/.]+)$/i;

/** Rewrites %%asset:path%% tokens with paths from an esbuild metafile. */
export function rewriteHtml(template, metafile, options = {}) {
  const assets = assetMap(metafile, options.stripPrefix ?? "");
  return template.replace(tokenRe, (_, rawName) => {
    const name = cleanPath(rawName);
    const matches = assets.get(name) ?? [];
    if (matches.length === 0) {
      throw new Error(`unknown asset token ${JSON.stringify(name)}`);
    }
    if (matches.length > 1) {
      throw new Error(`ambiguous asset token ${JSON.stringify(name)}: ${matches.join(", ")}`);
    }
    return matches[0];
  });
}

/** Builds unhashed-path to esbuild-output-path mappings from a metafile. */
export function assetMap(metafile, stripPrefix = "") {
  const assets = new Map();
  const prefix = cleanPath(stripPrefix);
  for (const output of Object.keys(metafile.outputs ?? {})) {
    const versioned = stripOutputPrefix(output, prefix);
    const name = unversionedPath(versioned);
    const matches = assets.get(name) ?? [];
    if (!matches.includes(versioned)) {
      matches.push(versioned);
    }
    assets.set(name, matches);
  }
  return assets;
}

/** Removes the Bazel package prefix from an esbuild output path. */
function stripOutputPrefix(output, prefix) {
  const value = cleanPath(output);
  if (prefix && value.startsWith(prefix + "/")) {
    return value.slice(prefix.length + 1);
  }
  return value;
}

/** Normalizes the small path surface supported by %%asset:...%% tokens. */
function cleanPath(value) {
  return String(value).trim().replace(/^\.\/+/, "").replace(/^\/+/, "").replace(/\/+$/, "");
}

/** Turns foo-HASH.ext into foo.ext, leaving unversioned names unchanged. */
function unversionedPath(value) {
  return value.replace(hashRe, "$1");
}

/** Runs the template rewriter as a command-line tool. */
function main(argv) {
  const { values: args } = parseArgs({
    args: argv,
    options: {
      template: { type: "string" },
      metafile: { type: "string" },
      out: { type: "string" },
      "strip-prefix": { type: "string" },
    },
    strict: true,
  });
  for (const key of ["template", "metafile", "out"]) {
    if (!args[key]) throw new Error(`missing --${key}`);
  }

  const template = fs.readFileSync(args.template, "utf8");
  const metafile = JSON.parse(fs.readFileSync(args.metafile, "utf8"));
  const html = rewriteHtml(template, metafile, { stripPrefix: args["strip-prefix"] });
  fs.mkdirSync(path.dirname(args.out), { recursive: true });
  fs.writeFileSync(args.out, html);
}

if (process.argv[1] && import.meta.url === "file://" + process.argv[1]) {
  try {
    main(process.argv.slice(2));
  } catch (error) {
    console.error(error.message);
    process.exit(1);
  }
}

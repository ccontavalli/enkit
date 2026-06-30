#!/usr/bin/env node

import assert from "node:assert/strict";
import { assetMap, rewriteHtml } from "./rewrite_html.mjs";

const metafile = {
  outputs: {
    "proxy/enproxy/ui/control/control_ui/control_main-ABCD1234.js": {},
    "proxy/enproxy/ui/control/control_ui/control_main-DCBA4321.css": {},
  },
};

const options = { stripPrefix: "proxy/enproxy/ui/control/" };

assert.equal(
  rewriteHtml(
    '<link href="%%asset:control_ui/control_main.css%%"><script src="%%asset:control_ui/control_main.js%%"></script>',
    metafile,
    options,
  ),
  '<link href="control_ui/control_main-DCBA4321.css"><script src="control_ui/control_main-ABCD1234.js"></script>',
);

assert.equal(rewriteHtml("<p>no tokens</p>", metafile, options), "<p>no tokens</p>");

assert.deepEqual(assetMap(metafile, options.stripPrefix), new Map([
  ["control_ui/control_main.js", ["control_ui/control_main-ABCD1234.js"]],
  ["control_ui/control_main.css", ["control_ui/control_main-DCBA4321.css"]],
]));

assert.throws(
  () => rewriteHtml("%%asset:missing.js%%", metafile, options),
  /unknown asset token "missing\.js"/,
);

assert.throws(
  () =>
    rewriteHtml("%%asset:control_ui/control_main.js%%", {
      outputs: {
        "control_ui/control_main-11111111.js": {},
        "control_ui/control_main-22222222.js": {},
      },
    }),
  /ambiguous asset token/,
);

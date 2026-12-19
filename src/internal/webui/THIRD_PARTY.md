# Third-party code in the web UI

`static/vendor/ui.js`, `markdown.js` and `force.js` are minified bundles (esbuild) of the libraries below. They are committed so that `go build` needs no Node toolchain. To regenerate: `cd vendor-src && npm install && npm run build`. Versions are pinned in `vendor-src/package.json`.

| Library | Version | License | Used for |
|---|---|---|---|
| [Preact](https://preactjs.com) | 10.26.4 | MIT | UI components and hooks |
| [htm](https://github.com/developit/htm) | 3.1.1 | Apache-2.0 | JSX-like templates without a build step |
| [markdown-it](https://github.com/markdown-it/markdown-it) | 14.1.0 | MIT | Markdown parsing (raw HTML disabled) |
| [DOMPurify](https://github.com/cure53/DOMPurify) | 3.2.4 | Apache-2.0 or MPL-2.0 | Sanitizing rendered note HTML |
| [highlight.js](https://highlightjs.org) | 11.11.1 | BSD-3-Clause | Code block highlighting (common languages) |
| [d3-force](https://github.com/d3/d3-force) | 3.0.0 | ISC | Force simulation for the graph |

Their license texts ship with each package in `node_modules` after `npm install`; the minified bundles keep the code, not the banners.

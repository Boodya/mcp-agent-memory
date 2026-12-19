// Regenerates ../static/vendor/*.js. Run: npm install && npm run build
import { build } from 'esbuild';
import { mkdirSync, writeFileSync } from 'node:fs';

mkdirSync('./entries', { recursive: true });
writeFileSync('./entries/ui.js', `
import { h, render, Fragment } from 'preact';
import { useState, useEffect, useMemo, useRef, useCallback, useLayoutEffect } from 'preact/hooks';
import htm from 'htm';
const html = htm.bind(h);
export { h, render, Fragment, html, useState, useEffect, useMemo, useRef, useCallback, useLayoutEffect };
`);
writeFileSync('./entries/markdown.js', `
import MarkdownIt from 'markdown-it';
import DOMPurify from 'dompurify';
import hljs from 'highlight.js/lib/common';
export { MarkdownIt, DOMPurify, hljs };
`);
writeFileSync('./entries/force.js', `
export { forceSimulation, forceLink, forceManyBody, forceCenter, forceCollide, forceX, forceY } from 'd3-force';
`);

for (const name of ['ui', 'markdown', 'force']) {
  await build({
    entryPoints: [`./entries/${name}.js`],
    outfile: `../static/vendor/${name}.js`,
    bundle: true, format: 'esm', minify: true, target: 'es2020', legalComments: 'none', logLevel: 'info',
  });
}

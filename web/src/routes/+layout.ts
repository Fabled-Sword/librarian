// No SSR and no prerendering: the Go binary serves a static shell and the
// router runs in the browser. Both flags matter — leaving prerender on makes
// the build emit per-route index.html files, which is exactly the layout
// web/embed.go's fallback is written to not need.
export const ssr = false;
export const prerender = false;

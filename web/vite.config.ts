import { createReadStream, existsSync, readFileSync, readdirSync, statSync } from 'node:fs';
import { join, normalize } from 'node:path';
import { fileURLToPath } from 'node:url';
import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import { vitePreprocess } from '@sveltejs/vite-plugin-svelte';
import tailwindcss from '@tailwindcss/vite';
import { svelteTesting } from '@testing-library/svelte/vite';
import type { Plugin } from 'vite';
// From vitest/config, not vite: since vitest 5 it no longer adds `test` to
// Vite's own config type, so only its defineConfig knows the block below.
import { defineConfig } from 'vitest/config';

/**
 * PDF.js's own data, served from the app at /pdfjs/: the
 * character maps CJK text needs, the standard fonts a PDF names without
 * embedding, the decoders for JPEG 2000 and JBIG2 images, and its colour
 * profile. Without them PDF.js would draw some books wrong rather than reach
 * out for them — and the app reaches nowhere. Their licences go with them.
 */
function pdfjsData(): Plugin {
	const root = fileURLToPath(new URL('./node_modules/pdfjs-dist/', import.meta.url));
	const DIRS = ['cmaps', 'standard_fonts', 'wasm', 'iccs'];
	return {
		name: 'pdfjs-data',
		configureServer(server) {
			server.middlewares.use('/pdfjs', (req, res, next) => {
				const path = normalize(decodeURIComponent((req.url ?? '').split('?')[0]));
				const dir = path.split('/').filter(Boolean)[0];
				const file = join(root, path);
				if (!DIRS.includes(dir) || !file.startsWith(root) || !existsSync(file)) return next();
				if (!statSync(file).isFile()) return next();
				if (file.endsWith('.wasm')) res.setHeader('Content-Type', 'application/wasm');
				createReadStream(file).pipe(res);
			});
		},
		generateBundle() {
			// The browser's build only; the server's has no use for them.
			if (this.environment?.name !== 'client') return;
			for (const dir of DIRS)
				for (const name of readdirSync(join(root, dir)))
					this.emitFile({
						type: 'asset',
						fileName: `pdfjs/${dir}/${name}`,
						source: readFileSync(join(root, dir, name))
					});
		}
	};
}

export default defineConfig({
	plugins: [
		tailwindcss(),
		sveltekit({
			preprocess: vitePreprocess(),
			// A pure SPA: ONE html document plus hashed assets, no per-route
			// directories. `fallback` is what makes that document the answer for
			// every client route, and web/embed.go is the server half of the same
			// idea — see the comment there, it is the trap this pairing exists to
			// avoid.
			adapter: adapter({ fallback: 'index.html', strict: false }),
			// A TAB OPEN ACROSS A DEPLOY learns of it. Moving between pages loads no
			// code, so a Settings tab opened before a fix went on sending the old
			// field's number until it was reloaded. Polled,
			// the next navigation after a new build is a full page load.
			version: { pollInterval: 60_000 }
		}),
		svelteTesting(),
		pdfjsData()
	],
	test: {
		environment: 'jsdom',
		// Runs before every suite. See the file — Node's own partial
		// localStorage shadows jsdom's and the polyfill is not optional.
		setupFiles: ['./vitest.setup.ts'],
		include: ['src/**/*.{test,spec}.{js,ts}']
	}
});

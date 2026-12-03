import { readFileSync } from 'node:fs';
import { join, relative } from 'node:path';
import { describe, expect, it } from 'vitest';

import { SRC, stripComments, walkSources } from './sources.testsupport';

// No third party draws a pixel and nothing is fetched while the app runs:
// asserted rather than trusted to review.
//
// The failure this catches does not error. A blocked, throttled or simply slow
// asset host renders the page in the fallback stack with nothing in the
// console — the app looks merely *wrong*. And it leaks: a remote asset hands
// that host every visitor's IP and User-Agent on every page load, including the
// sign-in page, before anybody has authenticated.
//
// Source-level rather than build-output, deliberately. `npm test` runs BEFORE
// `npm run build` in CI, so a test reading `build/` would be checking whatever
// the last build left behind — an assertion that passes for the wrong reason.
// The regression that actually happens is someone pasting a library's install
// snippet into a file, and that is visible here the moment it is written.
// The image smoke test in the publish lane checks the served artifact as well.

/** Files that can pull in a remote asset. */
const SCANNED = ['.css', '.svelte', '.html'];

/**
 * Hosts that would be fetched at render time. Deliberately broad: matching a
 * known-bad list would miss the next CDN somebody reaches for.
 */
const REMOTE = /(?:href|src|url\(|@import\s+)['"(\s]*https?:\/\//i;

/** `preconnect`/`dns-prefetch` leak the same information without an asset. */
const PRECONNECT = /rel=["']?(?:preconnect|dns-prefetch)/i;

describe('the app draws itself with no third-party host', () => {
	const files = walkSources(SRC, SCANNED);

	it('finds files to check, so a broken walk cannot pass silently', () => {
		// Without this the suite is green when `walk` returns nothing — which is
		// the same shape of bug the assertion below exists to prevent.
		expect(files.length).toBeGreaterThan(5);
	});

	it.each(files.map((f) => [relative(SRC, f), f]))(
		'%s references no remote asset',
		(_name, file) => {
			const source = stripComments(readFileSync(file, 'utf8'));
			expect(REMOTE.test(source), `remote asset referenced in ${file}`).toBe(false);
			expect(PRECONNECT.test(source), `preconnect in ${file}`).toBe(false);
		}
	);

	it('serves all three design-system faces from its own origin', () => {
		// The positive half. Asserting only "nothing remote" would also pass if
		// somebody deleted the fonts entirely and left the fallback stacks.
		const css = readFileSync(join(SRC, 'lib/fonts.css'), 'utf8');
		for (const family of ['Fraunces', 'Inter', 'JetBrains Mono']) {
			expect(css).toContain(`font-family: '${family}'`);
		}
		// Every src: is a local relative path.
		const sources = [...css.matchAll(/src:\s*url\(([^)]+)\)/g)].map((m) => m[1]);
		expect(sources.length).toBeGreaterThan(10);
		for (const src of sources) {
			expect(src).toMatch(/^'\.\/fonts\/[a-z0-9-]+\.woff2'$/);
		}
	});
});

import { existsSync, readdirSync, statSync } from 'node:fs';
import { join } from 'node:path';

/**
 * Locating and walking the web sources, for the tests that assert something
 * about the repository rather than about a component.
 *
 * NOT a `.test.ts` file — vitest's include pattern ends in `.test.ts`, so this
 * name is picked up by nothing and runs as no suite.
 */

/**
 * Where the sources are.
 *
 * NOT derived from import.meta.url: under vitest that resolves against Vite's
 * ROOT rather than the filesystem, so `new URL('..', import.meta.url).pathname`
 * yields "/src" — a path that exists nowhere, and the suite fails with an
 * ENOENT that says nothing about why.
 *
 * Both candidates are tried so a suite works whether it is run from web/
 * (which is what CI does) or from the repository root.
 */
export const SRC: string = (() => {
	const found = [join(process.cwd(), 'src'), join(process.cwd(), 'web', 'src')].find((dir) =>
		existsSync(dir)
	);
	if (!found) {
		// Loud rather than an empty walk. A repository-wide assertion that
		// silently scans nothing passes for the worst possible reason.
		throw new Error(`cannot locate the web sources from ${process.cwd()}`);
	}
	return found;
})();

/** Every file under `dir` with one of `extensions`, recursively. */
export function walkSources(dir: string, extensions: string[]): string[] {
	const out: string[] = [];
	for (const entry of readdirSync(dir)) {
		if (entry === 'node_modules' || entry === '.svelte-kit') continue;
		const full = join(dir, entry);
		if (statSync(full).isDirectory()) out.push(...walkSources(full, extensions));
		else if (extensions.some((ext) => entry.endsWith(ext))) out.push(full);
	}
	return out;
}

/**
 * Strip comments before matching.
 *
 * NOT optional for a repository-wide assertion. Every file involved carries
 * prose EXPLAINING the rule being enforced, and that prose contains the very
 * strings it warns about — a remote URL in a comment about not using remote
 * URLs, a dead token name in a comment about that token being dead. A check
 * that matched them would fail on the documentation of its own rule.
 */
export function stripComments(source: string): string {
	return source
		.replace(/\/\*[\s\S]*?\*\//g, '') // CSS and JS block comments
		.replace(/<!--[\s\S]*?-->/g, '') // HTML and Svelte comments
		.replace(/^\s*\/\/.*$/gm, ''); // line comments
}

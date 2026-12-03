import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

import { SRC, stripComments, walkSources } from './sources.testsupport';

/**
 * The stylesheets are read as text because jsdom cannot see what these catch:
 * an undefined custom property resolves to nothing rather than to an error, so
 * `background: var(--fs-no-such-token)` builds, type-checks and passes every
 * rendering test while the page shows straight through.
 */

/** Declarations — `--fs-x: value` — as opposed to uses. */
function definedTokens(): Set<string> {
	const names = new Set<string>();
	for (const file of walkSources(SRC, ['.css'])) {
		for (const m of readFileSync(file, 'utf8').matchAll(/(--fs-[a-z0-9-]+)\s*:/g)) {
			names.add(m[1]);
		}
	}
	return names;
}

describe('design tokens', () => {
	it('defines every token the app asks for', () => {
		const known = definedTokens();
		// The walk found the stylesheets at all. Without this the test passes
		// vacuously the day someone moves tokens.css.
		expect(known.size).toBeGreaterThan(20);

		const missing: string[] = [];
		for (const file of walkSources(SRC, ['.css', '.svelte'])) {
			// Comments stripped, so a comment naming a token is not a use.
			const text = stripComments(readFileSync(file, 'utf8'));
			for (const m of text.matchAll(/var\(\s*(--fs-[a-z0-9-]+)\s*([,)])/g)) {
				const [, name, next] = m;
				// A use WITH a fallback — var(--x, 4px) — cannot silently
				// vanish, so it is allowed even where nothing defines the name.
				if (next === ',') continue;
				if (!known.has(name)) missing.push(`${name} used in ${file.slice(SRC.length + 1)}`);
			}
		}
		expect(missing, 'an undefined token resolves to nothing and fails silently').toEqual([]);
	});

	// --fs-border is the whole shorthand, `0.5px solid <colour>`, so
	// `1px solid var(--fs-border)` is `1px solid 0.5px solid <colour>`: invalid,
	// dropped by the browser, and the edge simply is not there. The pattern
	// leaves `2px solid var(--fs-border-color)` alone.
	it('never wraps the border shorthand in another border', () => {
		const wrapped: string[] = [];
		for (const file of walkSources(SRC, ['.css', '.svelte'])) {
			const text = stripComments(readFileSync(file, 'utf8'));
			if (/(solid|dashed|dotted)\s+var\(\s*--fs-border(-hover|-active)?\s*\)/.test(text)) {
				wrapped.push(file.slice(SRC.length + 1));
			}
		}
		expect(
			wrapped,
			'use `border: var(--fs-border)`, or `--fs-border-color` for a width of your own'
		).toEqual([]);
	});

	// Each is a literal the design system names a token for: white on a
	// filled mark is --fs-text-on-action, a shadow is --fs-shadow-*, a
	// transition or a loop runs on the motion tokens, and the keyframes live
	// once, in components.css, beside the classes that use them. tokens.css is
	// where the literals are defined, so it is the one file not read.
	it('writes the token, not the literal it stands for', () => {
		const rules: [RegExp, string][] = [
			[/#fff(fff)?\b|:\s*white\b(?!-)/i, 'white — use --fs-text-on-action'],
			[/rgba?\(/, 'a raw rgb colour — use a shadow, overlay or surface token'],
			[/(?:transition|animation)\s*:[^;]*\d(?:ms|s)\b/, 'a raw duration — use --fs-dur-*'],
			[/@keyframes/, 'keyframes outside components.css']
		];
		const found: string[] = [];
		for (const file of walkSources(SRC, ['.css', '.svelte'])) {
			const name = file.slice(SRC.length + 1);
			if (name === 'lib/tokens.css') continue;
			// A component's STYLE only: `transition:fade` is a Svelte directive
			// in the markup, not a CSS duration.
			const source = readFileSync(file, 'utf8');
			const css = name.endsWith('.svelte')
				? [...source.matchAll(/<style[^>]*>([\s\S]*?)<\/style>/g)].map((m) => m[1]).join('\n')
				: source;
			const text = stripComments(css);
			for (const [pattern, what] of rules) {
				if (what.startsWith('keyframes') && name === 'lib/components.css') continue;
				if (pattern.test(text)) found.push(`${what} in ${name}`);
			}
		}
		expect(found).toEqual([]);
	});
});

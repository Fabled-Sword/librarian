import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

import { SRC, stripComments, walkSources } from './sources.testsupport';

/**
 * EVERY BUTTON IS DRESSED. Tailwind's preflight strips every button of its
 * background, border and padding, so a button whose class has no rule left
 * behind it renders as a plain word, and nothing fails: not the build, not
 * svelte-check, not a test that clicks it by its name.
 *
 * So every button carries an `fs-btn` class, or its own file styles it, by
 * one of its classes or by the element, with a rule that gives it a look (a
 * background, a border, padding or an underline). A class with no such rule
 * behind it does not count: `.take { flex: none }` is exactly that.
 */

const LOOK = /(?:^|[;{\s])(?:background|border|padding|text-decoration)\s*:/;

/** Each rule of a stylesheet as its selector and its body. */
function rules(css: string): { selector: string; body: string }[] {
	return [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map((m) => ({
		selector: m[1].trim(),
		body: m[2]
	}));
}

/**
 * Every `<button ...>` opening tag in a component. Read to the `>` outside any
 * `{...}`, because a handler's `=>` is a `>` too and a pattern stopping there
 * misses every attribute after it.
 */
function buttonTags(source: string): { tag: string; at: number }[] {
	const out: { tag: string; at: number }[] = [];
	for (const m of source.matchAll(/<button\b/g)) {
		let depth = 0;
		let i = m.index + m[0].length;
		for (; i < source.length; i++) {
			const ch = source[i];
			if (ch === '{') depth++;
			else if (ch === '}') depth--;
			else if (ch === '>' && depth === 0) break;
		}
		out.push({ tag: source.slice(m.index, i + 1), at: m.index });
	}
	return out;
}

function dressed(tag: string, styled: { selector: string; body: string }[]): boolean {
	const attr = /\bclass="([^"]*)"/.exec(tag)?.[1] ?? '';
	if (/\bfs-btn\b/.test(attr) || /\bclass:fs-btn\b/.test(tag)) return true;
	const classes = attr.split(/\s+/).filter((c) => c && !c.includes('{'));
	return styled.some(
		(r) =>
			LOOK.test(r.body) &&
			(/(?:^|[\s,>+~])button\b(?![\w-])/.test(r.selector) ||
				classes.some((c) => new RegExp(`\\.${c}(?![\\w-])`).test(r.selector)))
	);
}

describe('buttons', () => {
	it('look like buttons', () => {
		const bare: string[] = [];
		let seen = 0;
		for (const file of walkSources(SRC, ['.svelte'])) {
			const source = stripComments(readFileSync(file, 'utf8'));
			const css = [...source.matchAll(/<style[^>]*>([\s\S]*?)<\/style>/g)]
				.map((m) => m[1])
				.join('\n');
			const styled = rules(css);
			for (const { tag, at } of buttonTags(source)) {
				seen++;
				if (!dressed(tag, styled)) {
					const line = source.slice(0, at).split('\n').length;
					bare.push(`${file.slice(SRC.length + 1)}:${line}`);
				}
			}
		}
		// The walk found the buttons at all, or this passes on an empty tree.
		expect(seen).toBeGreaterThan(50);
		expect(bare, 'give it fs-btn, or a rule of its own with a look').toEqual([]);
	});
});

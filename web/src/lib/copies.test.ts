import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

import { SRC, stripComments, walkSources } from './sources.testsupport';

/**
 * THE FAILURE THIS EXISTS FOR: a shared piece is made, the copies are moved
 * onto it, and the next change writes a copy again because nothing said it
 * existed. The drying audits folded four such families,
 * each grown one file at a time:
 *
 * - 47 test files stood up their own server: a stubbed fetch, a local
 *   `json()`, a hand-built JSON Response. One is now
 *   fetch.testsupport.
 * - Three components drew their own progress bar, a `role="progressbar"` and
 *   a span whose width was a percentage. One is now
 *   ProgressBar.
 * - Sixteen files styled their own `.chip`, `.badge` or `fs-tag`. One
 *   is now StatusChip, and a chip you press is FilterChip.
 * - Twenty-five components wrote a scoped rule that was only a flex column
 *   and a gap. One is now fs-stack in components.css.
 *
 * So each family has a structural mark, and outside the shared piece the mark
 * fails here. The message names what to use instead.
 *
 * FALSIFIED before committing: the same patterns, run over the tree
 * as it stood before each fold, report 47 test files at 1e8d52f, BookCard,
 * WantedList and DownloadRow at 2467be3^, and sixteen files (components.css
 * among them) at f0772ac^, and 36 column rules in 25 files at fafad7f. Over
 * the tree they guard, they report nothing.
 */

type Family = {
	what: string;
	extensions: string[];
	mark: RegExp;
	/**
	 * How many marks a file may carry: the shared piece itself without limit,
	 * and a documented exception exactly its own.
	 */
	allowed: Record<string, number>;
	/** At least this many files walked, or the guard passes on an empty tree. */
	floor: number;
};

const FAMILIES: Family[] = [
	{
		what: "a test's own server: use fakeFetch, json, inTurn or byPath from fetch.testsupport",
		extensions: ['.test.ts'],
		mark: /stubGlobal\(\s*['"]fetch['"]|(?:globalThis|window)\.fetch\s*=(?!=)|spyOn\(\s*(?:globalThis|window)\s*,\s*['"]fetch['"]|new Response\(\s*JSON\.stringify|function\s+json\s*\(|(?:const|let)\s+json\s*=/g,
		// The deadline check asserts on the RequestInit — its AbortSignal —
		// which a Call does not carry.
		allowed: { 'lib/api.test.ts': 1 },
		floor: 50
	},
	{
		what: 'a hand-drawn progress bar: use ProgressBar',
		extensions: ['.svelte'],
		mark: /role=["']progressbar["']|<progress\b|style="[^"]*\bwidth:\s*\{[^}]*\}\s*%|style:width=/g,
		allowed: { 'lib/ProgressBar.svelte': Infinity },
		floor: 100
	},
	{
		what: 'an ad-hoc chip: use StatusChip, or FilterChip for one you press',
		extensions: ['.svelte', '.css'],
		mark: /\.(?:chip|badge|fs-tag)(?![\w-])|class="[^"]*\b(?:chip|badge|fs-tag)\b/g,
		allowed: { 'lib/StatusChip.svelte': Infinity, 'lib/FilterChip.svelte': Infinity },
		floor: 100
	},
	{
		what: 'a scoped column with a gap and nothing else: use fs-stack, fs-stack--1, --2 or --4',
		extensions: ['.svelte'],
		mark: /\{\s*(?:(?:display:\s*flex|flex-direction:\s*column|gap:\s*var\(--fs-space-[1-4]\));\s*){3}\}/g,
		allowed: {},
		floor: 100
	}
];

describe('shared pieces', () => {
	for (const family of FAMILIES) {
		it(`are not copied: ${family.what}`, () => {
			const copies: string[] = [];
			let walked = 0;
			for (const file of walkSources(SRC, family.extensions)) {
				walked++;
				const name = file.slice(SRC.length + 1);
				const source = stripComments(readFileSync(file, 'utf8'));
				const marks = [...source.matchAll(family.mark)];
				if (marks.length > (family.allowed[name] ?? 0)) {
					for (const m of marks) {
						copies.push(`${name}:${source.slice(0, m.index).split('\n').length}`);
					}
				}
			}
			expect(walked).toBeGreaterThan(family.floor);
			expect(copies, family.what).toEqual([]);
		});
	}
});

import { describe, expect, it } from 'vitest';
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { join } from 'node:path';

// Every SVG this app ships is well-formed XML. A malformed one renders as
// nothing, with no error anywhere, and nothing in the build validates SVG:
// SvelteKit copies static/ through untouched and Go embeds whatever is there.
// The likeliest slip is a double hyphen inside an XML comment, which is
// illegal there, such as a comment naming a CSS custom property.

function svgFiles(dir: string, found: string[] = []): string[] {
	for (const entry of readdirSync(dir)) {
		if (entry === 'node_modules' || entry === '.svelte-kit' || entry === 'build') continue;
		const full = join(dir, entry);
		if (statSync(full).isDirectory()) svgFiles(full, found);
		else if (entry.endsWith('.svg')) found.push(full);
	}
	return found;
}

// Resolved from cwd, which vitest sets to the package directory. Named rather
// than derived from import.meta.url: that resolves against Vite's root under
// vitest, not the filesystem, which cost an afternoon in no-remote-assets.
const roots = ['static', 'src'];

const files = roots.flatMap((r) => {
	try {
		return svgFiles(r);
	} catch {
		return [];
	}
});

describe('shipped SVGs', () => {
	it('finds the files it is supposed to be checking', () => {
		// Without this the suite passes vacuously if the paths ever move — the
		// exact way a guard stops guarding without anyone noticing.
		expect(files.length).toBeGreaterThan(0);
	});

	it.each(files)('%s is well-formed XML', (file) => {
		const text = readFileSync(file, 'utf8');
		const doc = new DOMParser().parseFromString(text, 'image/svg+xml');
		const err = doc.querySelector('parsererror');
		expect(err?.textContent ?? '').toBe('');
	});

	// Asserted directly as well as through the parser, because whether a given
	// DOM implementation rejects this is not something to depend on.
	it.each(files)('%s has no double hyphen inside a comment', (file) => {
		const text = readFileSync(file, 'utf8');
		for (const [, inner] of text.matchAll(/<!--([\s\S]*?)-->/g)) {
			expect(inner, 'a double hyphen inside an XML comment makes the file malformed').not.toMatch(
				/--/
			);
		}
	});
});

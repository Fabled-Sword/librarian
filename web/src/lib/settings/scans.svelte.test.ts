import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ScanTracker, summarise, type Scan } from './scans.svelte';
import { ago } from '#lib/format.ts';
import { fakeFetch, inTurn, json } from '#lib/fetch.testsupport.ts';

// .svelte.test.ts, not .test.ts: the module under test uses runes, and the
// Svelte compiler only processes the rune-aware extensions.

function scan(over: Partial<Scan> = {}): Scan {
	return {
		id: 's1',
		root_folder_id: 'r1',
		library_id: 'l1',
		state: 'succeeded',
		mode: 'incremental',
		vanished: 0,
		rederived: 0,
		held_by_human: 0,
		files_seen: 0,
		directories: 10,
		confirmed: 8,
		needs_review: 0,
		skipped: 0,
		proposals: 0,
		errors: [],
		started_at: new Date().toISOString(),
		finished_at: new Date().toISOString(),
		...over
	};
}

afterEach(() => {
	vi.unstubAllGlobals();
	vi.useRealTimers();
});

describe('summarise', () => {
	// A walk of only some folders says so rather than reading as a look at
	// the whole library.
	it('names a walk of only some folders', () => {
		expect(summarise(scan({ paths: ['/books/A/One'], confirmed: 1 }))).toBe(
			'Scanned 1 new folder · 1 book'
		);
		expect(
			summarise(
				scan({ state: 'running', paths: ['/a', '/b'], files_seen: 3, directories: 2, confirmed: 0 })
			)
		).toBe('Scanning 2 new folders: reading 3 files across 2 folders…');
		expect(summarise(scan({ confirmed: 72 }))).toBe('Quick scan · 72 books');
	});

	it('counts what a finished scan found', () => {
		expect(summarise(scan({ confirmed: 72, needs_review: 3, skipped: 1 }))).toBe(
			'Quick scan · 72 books · 3 need review · 1 skipped'
		);
	});

	it('leaves out the zeroes rather than reporting them', () => {
		expect(summarise(scan({ confirmed: 72 }))).toBe('Quick scan · 72 books');
	});

	// Both modes are named: the counts have the same shape either way, so a
	// person who asked for a full rescan can only tell they got one from the
	// name. Two scans of one folder that did different work never read alike.
	it('names the mode on a quick scan, not only on a full one', () => {
		const quick = summarise(scan({ mode: 'incremental', confirmed: 213 }));
		const full = summarise(scan({ mode: 'full', confirmed: 213, rederived: 271 }));
		expect(quick).toContain('Quick scan');
		expect(full).toContain('Full rescan');
		expect(quick).not.toBe(full);
	});

	it('says how many books were re-decided, which is the work a full scan does', () => {
		expect(summarise(scan({ mode: 'full', confirmed: 70, rederived: 73 }))).toBe(
			'Full rescan · 70 books · 73 re-decided'
		);
	});

	// A quick scan re-decides nothing by design, so the phrase must be absent
	// rather than reading "0 re-decided" — the absence is the answer to "why
	// did my change not show up".
	it('does not claim a re-decide on a scan that cannot do one', () => {
		expect(summarise(scan({ mode: 'incremental', confirmed: 213 }))).not.toContain('re-decided');
	});

	// Never folded into the re-decided count: the scan declining to overrule a
	// person is the feature, and it has to be visible as its own number.
	it('reports the books a person had already answered separately', () => {
		const s = summarise(scan({ mode: 'full', confirmed: 70, rederived: 60, held_by_human: 4 }));
		expect(s).toContain('60 re-decided');
		expect(s).toContain('4 left as you answered');
	});

	it('counts unreadable folders, which are the ones worth chasing', () => {
		const s = scan({ confirmed: 5, errors: [{ dir: '/x', error: 'permission denied' }] });
		expect(summarise(s)).toContain('1 unreadable');
	});

	// The walk hashes every file BEFORE producing a directory, so files is the
	// only number that moves for the first hours of a scan. Leading with
	// anything else is what made a working scan read as frozen.
	it('leads with files while the walk is still reading', () => {
		expect(
			summarise(scan({ state: 'running', files_seen: 412, directories: 43, confirmed: 0 }))
		).toBe('Scanning: reading 412 files across 43 folders…');
	});

	it('switches to books once any have been catalogued', () => {
		expect(
			summarise(scan({ state: 'running', files_seen: 2026, directories: 72, confirmed: 30 }))
		).toBe('Scanning… 2026 files read · 30 books so far');
	});

	it('says starting rather than showing a row of zeroes', () => {
		// confirmed: 0 explicitly — the factory defaults it to 8, and a scan that
		// has read no files cannot have catalogued any books.
		expect(summarise(scan({ state: 'running', files_seen: 0, directories: 0, confirmed: 0 }))).toBe(
			'Scanning: starting…'
		);
	});

	// A full rescan is hours where a quick one is a minute. Someone deciding
	// whether to wait needs to know which they are watching BEFORE it finishes.
	it('names the mode while it is still running, not only when it is done', () => {
		expect(
			summarise(
				scan({ state: 'running', mode: 'full', files_seen: 0, directories: 0, confirmed: 0 })
			)
		).toBe('Full rescan: starting…');
		expect(
			summarise(
				scan({ state: 'running', mode: 'full', files_seen: 412, directories: 43, confirmed: 0 })
			)
		).toBe('Full rescan: reading 412 files across 43 folders…');
	});

	it('gives the reason a scan failed, not the word "failed"', () => {
		expect(summarise(scan({ state: 'failed', error: 'walk /nope: no such directory' }))).toBe(
			'walk /nope: no such directory'
		);
	});
});

describe('ago', () => {
	it('is empty for a scan that has not finished', () => {
		expect(ago(undefined)).toBe('');
	});
	it('does not render an unparseable date as NaN', () => {
		expect(ago('not a date')).toBe('');
	});
	it('reads as minutes', () => {
		expect(ago(new Date(Date.now() - 3 * 60_000).toISOString())).toBe('3 minutes ago');
	});
	it('singularises', () => {
		expect(ago(new Date(Date.now() - 61 * 60_000).toISOString())).toBe('1 hour ago');
	});
});

describe('ScanTracker', () => {
	beforeEach(() => {
		fakeFetch(() => json({ items: [scan()] }));
	});

	it('keys the latest scan by its folder', async () => {
		const t = new ScanTracker();
		await t.load();
		expect(t.for('r1')?.id).toBe('s1');
		expect(t.for('nobody')).toBeUndefined();
	});

	it('knows when nothing is running, so it can stop polling', async () => {
		const t = new ScanTracker();
		await t.load();
		expect(t.anyRunning()).toBe(false);
		t.byRoot['r1'] = scan({ state: 'running', finished_at: undefined });
		expect(t.anyRunning()).toBe(true);
	});

	it('reports a refused start instead of pretending it began', async () => {
		fakeFetch(() =>
			json(
				{ error: { code: 'conflict', message: 'A scan of this folder is already running.' } },
				409
			)
		);
		const t = new ScanTracker();
		await t.start('r1');

		expect(t.error).toMatch(/already running/i);
		expect(t.for('r1')).toBeUndefined();
		t.stop();
	});

	// If the next poll were armed after
	// the work instead of in a `finally`, one failed request would end the
	// updates and leave the UI showing "Scanning…" forever with no way back
	// short of a reload.
	it('keeps polling after a poll fails', async () => {
		vi.useFakeTimers();

		const running = scan({ state: 'running', finished_at: undefined });
		fakeFetch(
			inTurn(
				() => json({ items: [running] }), // initial load
				() => Promise.reject(new TypeError('Failed to fetch')), // the poll that fails
				() => json({ items: [scan({ state: 'succeeded' })] }) // the one after
			)
		);

		const t = new ScanTracker();
		await t.watch();
		expect(t.anyRunning()).toBe(true);

		await vi.advanceTimersByTimeAsync(5000);
		expect(t.error, 'a failed poll should be reported').toBeTruthy();
		expect(t.for('r1')?.state, 'and must not invent an outcome').toBe('running');

		// The assertion that matters: another tick happened at all.
		await vi.advanceTimersByTimeAsync(5000);
		expect(t.for('r1')?.state).toBe('succeeded');
		expect(t.error).toBe('');

		t.stop();
	});

	it('stops polling when told to, so a closed tab leaves no timer', async () => {
		vi.useFakeTimers();
		const calls = fakeFetch(() =>
			json({ items: [scan({ state: 'running', finished_at: undefined })] })
		);

		const t = new ScanTracker();
		await t.watch();
		t.stop();

		const before = calls.length;
		await vi.advanceTimersByTimeAsync(30_000);
		expect(calls.length).toBe(before);
	});
});

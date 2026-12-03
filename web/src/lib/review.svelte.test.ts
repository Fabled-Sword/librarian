import { afterEach, describe, expect, it, vi } from 'vitest';

import {
	Review,
	THIN_EVIDENCE,
	alertEvidence,
	alertHeadline,
	alertMessage,
	badge,
	corroboration,
	doubt,
	evidenceRows,
	relationLabel,
	signalLabel,
	type GroupingSignals,
	type ReviewGrouping,
	type ReviewPair
} from './review.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { verdictLabel } from '#lib/signals.ts';

function grouping(over: Partial<ReviewGrouping> = {}): ReviewGrouping {
	return {
		id: 'g1',
		edition_id: 'e1',
		library_id: 'l1',
		title: 'The Monster Men',
		format: 'audiobook',
		status: 'needs_review',
		confidence: 0.62,
		...over
	};
}

function pair(over: Partial<ReviewPair> = {}): ReviewPair {
	return {
		id: 'p1',
		proposed: 'same',
		confidence: 0.8,
		left: {
			grouping_id: 'ga',
			edition_id: 'ea',
			title: 'Part 1',
			library_id: 'l1',
			library_name: 'Audiobooks'
		},
		right: {
			grouping_id: 'gb',
			edition_id: 'eb',
			title: 'Part 2',
			library_id: 'l1',
			library_name: 'Audiobooks'
		},
		...over
	};
}

function serve(
	queue: Partial<{
		groupings: unknown[];
		pairs: unknown[];
		alerts: unknown[];
		totals: unknown;
		page: unknown;
	}>
) {
	return fakeFetch(({ url, method }) => {
		if (method !== 'GET') return json({ ok: true });
		// /files answers with a Page, not the queue envelope — a stub that
		// returned the same body for both made `files[id]` undefined and hid
		// the caching guard entirely.
		if (url.includes('/files')) return json({ items: [] });
		return json({ groupings: [], pairs: [], alerts: [], ...queue });
	});
}

afterEach(() => {
	vi.unstubAllGlobals();
	badge.count = 0;
});

describe('answering an alert card', () => {
	function misfiled(over: Record<string, unknown> = {}) {
		return {
			id: 'a1',
			library_id: 'l1',
			entity_kind: 'edition',
			entity_id: 'e9',
			field_name: 'format',
			kind: 'misfiled_format',
			severity: 'warning',
			detail: {
				message: 'holds 14 audiobook files but sits in a ebook library',
				source: 'scanner'
			},
			raised_at: '2026-09-08T21:51:07Z',
			book_title: 'The Railway Children',
			...over
		};
	}

	it('drops the card and the backlog together', async () => {
		serve({
			alerts: [misfiled()],
			totals: { groupings: 0, pairs: 0, alerts: 7, all: 7 }
		});
		const review = new Review();
		await review.load();

		await review.dismissAlert('a1');

		expect(review.alerts).toHaveLength(0);
		// 7 outstanding, not the one that was on screen: a badge that counted
		// the page would read 0 here and look like the queue had emptied.
		expect(review.totals.alerts).toBe(6);
		expect(review.totals.all).toBe(6);
	});

	it('reports a refusal and keeps the card', async () => {
		// A failure that silently removed the card would leave the person
		// believing it had been answered when it had not.
		fakeFetch(({ method }) => {
			if (method !== 'GET') {
				return json({ error: { message: 'That alert has already been dismissed.' } }, 409);
			}
			return json({ groupings: [], pairs: [], alerts: [misfiled()] });
		});
		const review = new Review();
		await review.load();

		await review.dismissAlert('a1');

		expect(review.alerts).toHaveLength(1);
		expect(review.error).not.toBe('');
	});
});

describe('evidenceRows', () => {
	// Deliberately generic: signals and evidence are jsonb because the signal
	// set is expected to change, and a renderer that knew their shape would
	// silently stop showing a signal it did not recognise.
	it('humanises keys and keeps values readable', () => {
		expect(evidenceRows({ total_runtime: 43500.5, tags_agree: true })).toEqual([
			{ label: 'Total runtime', value: '43500.50' },
			{ label: 'Tags agree', value: 'yes' }
		]);
	});

	it('flattens a nested object rather than printing [object Object]', () => {
		expect(evidenceRows({ runtime: { stated: 12, measured: 11.97 } })[0].value).toBe(
			'Stated: 12; Measured: 11.97'
		);
	});

	it('joins arrays', () => {
		expect(evidenceRows({ matched: ['asin', 'isbn'] })[0].value).toBe('asin, isbn');
	});

	it('renders a missing value as a dash rather than "null"', () => {
		expect(evidenceRows({ narrator: null })[0].value).toBe('—');
	});

	it('is empty for nothing, so the caller can just check length', () => {
		expect(evidenceRows(undefined)).toEqual([]);
	});
});

describe('relationLabel', () => {
	// Consequences, not jargon — "part_of" is the case where being wrong
	// deletes half a book.
	it('says what a relation means', () => {
		expect(relationLabel('part_of')).toBe('Halves of one release');
		expect(relationLabel('same')).toBe('One recording, filed twice');
	});
	it('falls back to the raw value rather than rendering nothing', () => {
		expect(relationLabel('something_new')).toBe('something_new');
	});
});

describe('Review', () => {
	it('loads all three queues and counts them into the badge', async () => {
		serve({ groupings: [grouping()], pairs: [pair()], alerts: [] });
		const r = new Review();
		await r.load();

		expect(r.groupings).toHaveLength(1);
		expect(r.pairs).toHaveLength(1);
		expect(r.total).toBe(2);
		expect(badge.count, 'the nav badge must agree with the page').toBe(2);
	});

	// THE BADGE COUNTS THE BACKLOG, NOT THE PAGE.
	//
	// Each of the three lists is capped at 50 server-side, so summing their
	// lengths read far more than was actually waiting — and it could never fall, because clearing the
	// visible fifty only pulls the next fifty into the same cap.
	it('reports what is outstanding rather than what fits on the page', async () => {
		serve({
			groupings: [grouping()],
			pairs: [pair()],
			alerts: [],
			totals: { groupings: 85, pairs: 34, alerts: 26, all: 145 }
		});
		const r = new Review();
		await r.load();
		await badge.refresh();

		expect(badge.count, 'the badge must show the backlog, not the page').toBe(145);
		// And the page knows the difference, so it can say which it is showing.
		expect(r.groupings).toHaveLength(1);
		expect(r.totals.groupings).toBe(85);
	});

	// A server that predates the field must not make the badge read zero.
	it('falls back to counting the page when the server sends no totals', async () => {
		serve({ groupings: [grouping()], pairs: [pair()], alerts: [] });
		const r = new Review();
		await r.load();
		await badge.refresh();

		expect(badge.count).toBe(2);
		expect(r.totals.all).toBe(2);
	});

	it('is empty only after a successful load that returned nothing', async () => {
		serve({});
		const r = new Review();
		expect(r.isEmpty, 'must not claim empty while still loading').toBe(false);
		await r.load();
		expect(r.isEmpty).toBe(true);
	});

	// Removing locally rather than reloading: a reload reorders the whole queue
	// under someone working down it.
	it('drops an answered grouping without refetching the queue', async () => {
		const calls = serve({ groupings: [grouping(), grouping({ id: 'g2' })] });
		const r = new Review();
		await r.load();
		const afterLoad = calls.length;

		await r.resolveGrouping('g1', 'one_book');

		expect(r.groupings.map((g) => g.id)).toEqual(['g2']);
		expect(badge.count).toBe(1);
		// One POST, and no re-GET of the queue.
		expect(calls.length).toBe(afterLoad + 1);
		expect(calls.at(-1)?.url).toContain('/api/review/groupings/g1');
		expect(calls.at(-1)?.body).toEqual({ answer: 'one_book' });
	});

	// The answer that did not exist. Every card in a real review queue was a
	// folder holding several books, and the only button said "Yes, one book".
	it('can answer no, and sends it as an answer rather than a second endpoint', async () => {
		const calls = serve({ groupings: [grouping()] });
		const r = new Review();
		await r.load();

		await r.resolveGrouping('g1', 'not_one_book');

		expect(r.groupings).toHaveLength(0);
		expect(calls.at(-1)?.body).toEqual({ answer: 'not_one_book' });
	});

	it('sends the resolution and which side survives', async () => {
		const calls = serve({ pairs: [pair()] });
		const r = new Review();
		await r.load();

		await r.resolvePair('p1', 'part_of', 'gb');

		const post = calls.at(-1);
		expect(post?.url).toContain('/api/review/pairs/p1');
		expect(post?.body).toEqual({ resolution: 'part_of', keep: 'gb' });
		expect(r.pairs).toHaveLength(0);
	});

	// A refused answer must leave a row you can try again, not one that has
	// vanished from a queue the server still holds.
	it('keeps the row when the server refuses', async () => {
		fakeFetch(({ method }) => {
			if (method !== 'GET') {
				return json(
					{ error: { code: 'conflict', message: 'That book has reading progress on it.' } },
					409
				);
			}
			return json({ groupings: [], pairs: [pair()], alerts: [] });
		});
		const r = new Review();
		await r.load();

		await r.resolvePair('p1', 'same', 'ga');

		expect(r.pairs).toHaveLength(1);
		expect(r.error).toMatch(/reading progress/i);
		expect(r.busy['p1'], 'the row must be answerable again').toBeFalsy();
	});

	it('loads the files behind a grouping once, not on every open', async () => {
		const calls = serve({ groupings: [grouping()] });
		const r = new Review();
		await r.load();
		const afterLoad = calls.length;

		await r.showFiles('g1');
		await r.showFiles('g1');

		expect(calls.length).toBe(afterLoad + 1);
	});

	it('reports a failed load rather than showing an empty queue', async () => {
		fakeFetch(() => Promise.reject(new TypeError('Failed to fetch')));
		const r = new Review();
		await r.load();

		expect(r.error).toMatch(/reach the server/i);
		expect(r.isEmpty, 'a failure is not an empty queue').toBe(false);
	});
});

// ---------------------------------------------------------------- the finding

/**
 * The real payload from a real review queue, verbatim.
 *
 * `1 - The Monster Men (2012)` — 416 files in one folder, 54.86h of audio against a
 * stated 8.49h. Six checks, five of which agree, and the one that does not is
 * the entire reason the card exists. Rendered as a flat dump this was the
 * sixth clause of a semicolon-separated paragraph.
 */
function theMonsterMenSignals(): GroupingSignals {
	return {
		confidence: 0,
		evidence_weight: 0.95,
		floor_applied: false,
		file_count: 416,
		signals: [
			{
				name: 'album_consistency',
				weight: 0.3,
				verdict: 'agree',
				observation: 'one album across 416 files: "The Monster Men"'
			},
			{
				name: 'technical_profile',
				weight: 0.25,
				verdict: 'agree',
				observation: '416 files share one profile: mp3 22050Hz 1ch'
			},
			{
				name: 'runtime_cross_check',
				weight: 0.25,
				verdict: 'dissent',
				observation:
					'416 files summing to 54.86h against a stated 8.49h (+546.0%) — 6.5x the stated runtime: either several books share this folder, or the chapter list covers only part of one'
			},
			{
				name: 'track_completeness',
				weight: 0.2,
				verdict: 'silent',
				observation: 'no track numbers'
			},
			{
				name: 'mtime_clustering',
				weight: 0.05,
				verdict: 'agree',
				observation: '416 files spanning 4h49m20s'
			},
			{
				name: 'directory',
				weight: 0.1,
				verdict: 'agree',
				observation:
					'all files under "Edgar Rice Burroughs/The Monster Men/1 - The Monster Men (2012)"'
			}
		]
	};
}

describe('doubt', () => {
	it('leads with the check that disagreed, not the heaviest one', () => {
		const d = doubt(theMonsterMenSignals());
		// album_consistency carries 0.30 against runtime's 0.25 — weight alone
		// would have put the AGREEING check in the headline.
		expect(d.headline).toBe('The audio is longer than the metadata claims');
		expect(d.observation).toContain('54.86h');
		expect(d.observation).toContain('6.5x');
	});

	// The headline states the measurement, not a cause such as "several books
	// in one folder": that is one of two readings, and a correctly grouped book
	// with chapter stub files looks the same. A reader is not handed a
	// conclusion the check cannot support.
	it('names what was measured, never the cause it cannot establish', () => {
		const d = doubt(theMonsterMenSignals());
		expect(d.headline).not.toMatch(/several books/i);
		// Both readings are offered, in the engine's own words, below it.
		expect(d.observation).toMatch(/either several books share this folder/);
		expect(d.observation).toMatch(/chapter list covers only part of one/);
	});

	// No signal vetoes, but a stored row may still carry one and must still
	// render.
	it('honours a veto over a heavier dissent, for rows that still carry one', () => {
		const s = theMonsterMenSignals();
		s.vetoed_by = 'runtime_cross_check';
		// A heavier check also dissents, but the veto is what actually settled
		// the grouping — reporting the other one would misstate the decision.
		s.signals![0] = { ...s.signals![0], verdict: 'dissent' };
		expect(doubt(s).headline).toBe('The audio is longer than the metadata claims');
	});

	it('separates agreement from silence, and counts rather than lists them', () => {
		const d = doubt(theMonsterMenSignals());
		expect(d.agreed).toHaveLength(4);
		expect(d.silent).toHaveLength(1);
		expect(corroboration(d)).toBe('4 checks agree · 1 had nothing to say');
	});

	it('puts the disagreement first in the full list', () => {
		expect(doubt(theMonsterMenSignals()).all[0].name).toBe('runtime_cross_check');
	});

	it('carries the folder, so the reader knows where to go and fix it', () => {
		expect(doubt(theMonsterMenSignals()).location).toContain(
			'Edgar Rice Burroughs/The Monster Men/1 - The Monster Men (2012)'
		);
		// Absent rather than invented when the engine recorded no folder check.
		expect(doubt({ signals: [] }).location).toBe('');
	});

	// "Unsure" and "under-informed" are different states wanting different
	// answers from the reader, and a card that says "62% sure" says neither.
	it('says so when nothing disagreed at all', () => {
		const d = doubt({
			file_count: 2,
			signals: [
				{ name: 'album_consistency', weight: 0.3, verdict: 'silent', observation: 'no album tag' }
			]
		});
		expect(d.headline).toBe(THIN_EVIDENCE);
		expect(d.observation).toBe('');
	});

	it('survives a grouping with no signals recorded at all', () => {
		const d = doubt(undefined);
		expect(d.headline).toBe(THIN_EVIDENCE);
		expect(d.all).toEqual([]);
		expect(corroboration(d)).toBe('');
	});
});

describe('signalLabel', () => {
	it('names the checks in words a reader has a chance with', () => {
		expect(signalLabel('runtime_cross_check')).toBe('Total runtime');
		expect(signalLabel('mtime_clustering')).toBe('File dates');
	});

	// The property the generic renderer was protecting, kept: a signal the UI
	// has never heard of still appears, under its own humanised name, rather
	// than silently vanishing from the table.
	it('shows a signal it has never heard of instead of dropping it', () => {
		expect(signalLabel('narrator_agreement')).toBe('Narrator agreement');
	});
});

describe('alerts', () => {
	// scan_warning, misfiled_format and author_provenance_mismatch are raised
	// today; the map covers the detectors that are written so the fallback
	// stays rare.
	it('says what a kind means rather than printing it', () => {
		expect(alertHeadline('misfiled_format')).toBe('Filed in the wrong library');
		expect(alertHeadline('scan_warning')).toBe('Something to look at');
		// A file whose own metadata names a different AUTHOR than the folder it
		// is filed under; by title, a series folder and a wrong book look alike.
		expect(alertHeadline('author_provenance_mismatch')).toBe('This file is by a different author');
	});

	// A kind with no entry must still read as words, not vanish — a new
	// detector ships before anyone writes its headline.
	it('humanises a kind it has never seen', () => {
		expect(alertHeadline('chapter_gap_detected')).toBe('Chapter gap detected');
	});

	// Scan alerts carry a sentence written for a person, shown as a sentence
	// rather than as a "Message" row beside "Source: scanner".
	it('lifts the alert sentence out of the evidence table', () => {
		const detail = { message: 'Move the folder under an audiobook root.', source: 'scanner' };
		expect(alertMessage(detail)).toBe('Move the folder under an audiobook root.');
		expect(alertEvidence(detail)).toEqual([]);
	});

	// A structured alert has no sentence and still wants the table.
	it('keeps the table for an alert that is all values', () => {
		const detail = { audible: 'Sam Carter', google: 'R. Porter' };
		expect(alertMessage(detail)).toBe('');
		expect(alertEvidence(detail)).toHaveLength(2);
	});

	it('survives an alert with no detail at all', () => {
		expect(alertMessage(undefined)).toBe('');
		expect(alertEvidence(undefined)).toEqual([]);
	});
});

describe('verdictLabel', () => {
	it('says what a verdict means rather than naming it', () => {
		expect(verdictLabel('agree')).toBe('Agrees');
		expect(verdictLabel('dissent')).toBe('Disagrees');
		// Not "Silent", which reads as a check that chose not to speak.
		expect(verdictLabel('silent')).toBe('No data');
	});

	it('humanises a verdict it has never seen', () => {
		expect(verdictLabel('needs_data')).toBe('Needs data');
	});
});

describe('paging a queue that does not fit on one page', () => {
	// Alerts can run to hundreds while every list is capped at 50. Before
	// this, everything past the first page was unreachable by ANY caller.
	it('appends the next page instead of replacing what is loaded', async () => {
		serve({
			groupings: [grouping({ id: 'g1' })],
			pairs: [],
			alerts: [],
			totals: { groupings: 3, pairs: 0, alerts: 0, all: 3 },
			page: { groupings: 0, pairs: 0, alerts: 0 }
		});
		const r = new Review();
		await r.load();
		expect(r.hasMore('groupings'), 'one of three loaded').toBe(true);

		serve({
			groupings: [grouping({ id: 'g2' })],
			pairs: [],
			alerts: [],
			totals: { groupings: 3, pairs: 0, alerts: 0, all: 3 },
			page: { groupings: 1, pairs: 0, alerts: 0 }
		});
		await r.more('groupings');

		// APPENDED. Replacing would lose the reader's place mid-queue.
		expect(r.groupings.map((g) => g.id)).toEqual(['g1', 'g2']);
		expect(r.page.groupings).toBe(1);
	});

	// Answering removes the row from the BACKLOG, not only from the page.
	// Setting the badge to the page length dropped 920 to 133 on one answer,
	// which reads as the queue emptying itself.
	it('takes an answered item off the backlog', async () => {
		serve({
			groupings: [grouping({ id: 'g1' })],
			pairs: [],
			alerts: [],
			totals: { groupings: 69, pairs: 34, alerts: 817, all: 920 }
		});
		const r = new Review();
		await r.load();
		expect(badge.count).toBe(920);

		await r.resolveGrouping('g1', 'confirm');

		expect(r.totals.groupings, 'one fewer grouping outstanding').toBe(68);
		expect(r.totals.all).toBe(919);
		expect(badge.count, 'the badge must not fall to the page length').toBe(919);
	});
});

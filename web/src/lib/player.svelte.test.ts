import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { Player, clock, player, quality, type Track } from './player.svelte';
import { session } from './session.svelte';
import type { Book } from './catalogue.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// jsdom has no media pipeline: HTMLMediaElement.play rejects and currentTime is
// inert. This fake is enough to test the thing that actually matters here —
// the mapping between one book-position and (which file, how far in).
class FakeAudio {
	src = '';
	currentTime = 0;
	duration = NaN;
	playbackRate = 1;
	preload = '';
	paused = true;
	ended = false;
	private handlers: Record<string, (() => void)[]> = {};

	addEventListener(name: string, fn: () => void) {
		(this.handlers[name] ??= []).push(fn);
	}
	removeAttribute() {}
	load() {}
	async play() {
		this.paused = false;
		this.emit('play');
	}
	pause() {
		this.paused = true;
		this.emit('pause');
	}
	emit(name: string) {
		for (const fn of this.handlers[name] ?? []) fn();
	}
}

let audios: FakeAudio[] = [];

function book(over: Partial<Book> = {}): Book {
	return { id: 'b1', library_id: 'l1', title: 'The Monster Men', format: 'audiobook', ...over };
}

// Three files of 100 seconds each: a chapter-split rip in miniature.
const TRACKS = {
	tracks: [
		{
			id: 't1',
			ordinal: 0,
			stream_url: '/api/media/t1/stream',
			start_seconds: 0,
			duration_seconds: 100,
			size_bytes: 1000
		},
		{
			id: 't2',
			ordinal: 1,
			stream_url: '/api/media/t2/stream',
			start_seconds: 100,
			duration_seconds: 100,
			size_bytes: 1000
		},
		{
			id: 't3',
			ordinal: 2,
			stream_url: '/api/media/t3/stream',
			start_seconds: 200,
			duration_seconds: 100,
			size_bytes: 1000
		}
	],
	chapters: [
		{ ordinal: 0, title: 'One', start_seconds: 0, end_seconds: 100 },
		{ ordinal: 1, title: 'Two', start_seconds: 100, end_seconds: 200 },
		{ ordinal: 2, title: 'Three', start_seconds: 200, end_seconds: 300 }
	],
	total_seconds: 300
};

let puts: { url: string; body: Record<string, unknown> }[] = [];

function serve(savedSeconds = 0) {
	puts = [];
	fakeFetch(({ url, method, body }) => {
		if (method === 'PUT') {
			puts.push({ url, body: body as Record<string, unknown> });
			return json({ kind: 'seconds', value: '0', seconds: 0, progress_pct: 0 });
		}
		if (url.endsWith('/tracks')) return json(TRACKS);
		if (url.endsWith('/position')) {
			return json({
				kind: 'seconds',
				value: String(savedSeconds),
				seconds: savedSeconds,
				progress_pct: (savedSeconds / 300) * 100
			});
		}
		return json({});
	});
}

beforeEach(() => {
	audios = [];
	vi.stubGlobal(
		'Audio',
		class {
			constructor() {
				const a = new FakeAudio();
				audios.push(a);
				return a as unknown as HTMLAudioElement;
			}
		}
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.useRealTimers();
});

describe('quality', () => {
	const track: Track = {
		id: 't',
		ordinal: 0,
		stream_url: '',
		start_seconds: 0,
		duration_seconds: 1,
		size_bytes: 1
	};
	it('says the format and the bitrate, as the Android player does', () => {
		expect(quality({ ...track, codec: 'mp3', bitrate_kbps: 64 })).toBe('MP3 · 64 kbps');
	});
	it('says what it knows and leaves out what it does not', () => {
		expect(quality({ ...track, codec: 'aac' })).toBe('AAC');
		expect(quality({ ...track, bitrate_kbps: 128 })).toBe('128 kbps');
		expect(quality(track)).toBe('');
		expect(quality(null)).toBe('');
	});
});

describe('clock', () => {
	it('drops the hour when there is not one', () => {
		expect(clock(75)).toBe('1:15');
	});
	it('pads the minutes once there is an hour', () => {
		expect(clock(3675)).toBe('1:01:15');
	});
	it('does not render nonsense for a missing duration', () => {
		expect(clock(NaN)).toBe('0:00');
		expect(clock(-5)).toBe('0:00');
	});
});

describe('Player', () => {
	it('opens on the file that holds the saved position, not on the first one', async () => {
		serve(150); // mid-way through track 2
		const p = new Player();
		await p.open(book(), false);

		expect(p.index).toBe(1);
		// Resumed a few seconds early, and the offset is measured from THAT
		// file's start rather than the book's.
		expect(p.position).toBe(145);
		expect(audios[0].src).toBe('/api/media/t2/stream');
		expect(audios[0].currentTime).toBe(45);
	});

	it('never rewinds past the beginning of the book', async () => {
		serve(2);
		const p = new Player();
		await p.open(book(), false);
		expect(p.position).toBe(0);
		expect(p.index).toBe(0);
	});

	// THE WHOLE POINT: 300 seconds spread over three files is one timeline.
	it('seeks across a file boundary by swapping the source', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);
		expect(audios[0].src).toBe('/api/media/t1/stream');

		p.seek(250);
		expect(p.index).toBe(2);
		expect(audios[0].src).toBe('/api/media/t3/stream');
		expect(audios[0].currentTime).toBe(50);
	});

	it('seeks within one file without touching the source', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);
		const before = audios[0].src;

		p.seek(60);
		expect(audios[0].src).toBe(before);
		expect(audios[0].currentTime).toBe(60);
		expect(p.position).toBe(60);
	});

	it('clamps a seek to the book rather than running off either end', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);

		p.seek(99_999);
		expect(p.position).toBeLessThanOrEqual(300);
		p.seek(-50);
		expect(p.position).toBe(0);
	});

	it('advances to the next file when one ends', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);

		audios[0].emit('ended');
		expect(p.index).toBe(1);
		expect(audios[0].src).toBe('/api/media/t2/stream');
		// Advancing autoplays, which arms the save timer. Closed so the suite
		// does not leave an interval running.
		p.close();
	});

	it('stops at the end of the book rather than looping', async () => {
		serve(290);
		const p = new Player();
		await p.open(book(), false);
		expect(p.index).toBe(2);

		audios[0].emit('ended');
		expect(p.index).toBe(2);
		expect(p.playing).toBe(false);
	});

	// THE DRIFT CORRECTION. A probe that is wrong by a second per file is
	// wrong by minutes across a 416-file book, and every chapter mark after
	// the error lands further out.
	it('rewrites the later offsets when a file turns out to be a different length', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);

		audios[0].duration = 110; // the real file is ten seconds longer
		audios[0].emit('loadedmetadata');

		expect(p.tracks[0].duration_seconds).toBe(110);
		expect(p.tracks[1].start_seconds).toBe(110);
		expect(p.tracks[2].start_seconds).toBe(210);
		expect(p.total).toBe(310);
	});

	it('ignores a difference too small to matter', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);

		audios[0].duration = 100.02;
		audios[0].emit('loadedmetadata');
		expect(p.tracks[1].start_seconds).toBe(100);
	});

	it('knows which chapter a position falls in', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);

		p.seek(150);
		expect(p.chapter?.title).toBe('Two');
		p.seek(0);
		expect(p.chapter?.title).toBe('One');
	});

	// A physical transport control goes back to the START of the current track
	// before it goes to the previous one, and so does this.
	it('goes to the top of this chapter before the previous one', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);

		p.seek(150); // 50s into chapter Two
		p.jumpChapter(-1);
		expect(p.position).toBe(100); // the start of Two

		p.jumpChapter(-1);
		expect(p.position).toBe(0); // now One
	});

	it('sends the position on pause, and not once per tick', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);

		p.seek(120);
		await vi.waitFor(() => expect(puts.length).toBeGreaterThan(0));
		const n = puts.length;
		expect(puts[n - 1].body.seconds).toBe(120);
		// An observation time, so last-writer-wins compares listening times
		// rather than network arrival times.
		expect(typeof puts[n - 1].body.at).toBe('string');

		// Nothing moved, so nothing more is sent.
		await p.flush();
		expect(puts.length).toBe(n);
	});

	it('says a pause is a stop, once, even when the position was just saved', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);

		p.seek(120);
		await vi.waitFor(() => expect(puts.length).toBeGreaterThan(0));
		expect(puts[puts.length - 1].body.stopped).toBeUndefined();
		const n = puts.length;

		// Paused at the second just saved: sent again, this time as a stop,
		// which is what sends the reader's progress to Hardcover at once.
		audios[audios.length - 1].pause();
		await vi.waitFor(() => expect(puts.length).toBe(n + 1));
		expect(puts[n].body).toMatchObject({ seconds: 119, stopped: true });

		// A second stop at the same place says nothing new.
		await p.flush(true);
		expect(puts.length).toBe(n + 1);
	});

	// Playing again overlaps the moment of the pause rather than leaving a gap.
	it('steps back a second on a pause, and no further than the start of the file', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);
		const el = audios[audios.length - 1];

		p.seek(150);
		el.pause();
		expect(el.currentTime).toBe(49);
		expect(p.position).toBe(149);

		p.seek(200.5);
		const next = audios[audios.length - 1];
		next.pause();
		expect(next.currentTime).toBe(0);
		expect(p.position).toBe(200);
	});

	it('does not step back at the end of a file, which plays on into the next', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);
		const el = audios[audios.length - 1];

		p.seek(99);
		el.ended = true;
		el.pause();
		expect(el.currentTime).toBe(99);
	});

	it('does not step back when the player is put away', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);
		const el = audios[audios.length - 1];

		p.seek(150);
		p.close();
		expect(el.currentTime).toBe(50);
	});

	// The sleep timer, as the phone's.
	it('pauses when a countdown runs out, and turns itself off', async () => {
		vi.useFakeTimers();
		serve(0);
		const p = new Player();
		let t = 0;
		p.now = () => t;
		await p.open(book(), false);
		await p.play();

		p.sleepIn(15);
		expect(p.sleepMinutes).toBe(15);
		t = 14 * 60_000 + 1;
		vi.advanceTimersByTime(1_000);
		expect(p.sleepMinutes).toBe(1);
		expect(p.playing).toBe(true);

		t = 15 * 60_000;
		vi.advanceTimersByTime(1_000);
		expect(p.playing).toBe(false);
		expect(p.sleep.kind).toBe('off');
		p.close();
	});

	it('pauses when the chapter it was set in gives way to the next', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);
		await p.play();
		p.seek(150); // in chapter Two
		p.sleepAtChapterEnd();
		expect(p.sleep).toEqual({ kind: 'chapter', chapterStart: 100 });

		const el = audios[audios.length - 1];
		el.currentTime = 90; // still Two, at 190
		el.emit('timeupdate');
		expect(p.playing).toBe(true);

		p.seek(205); // into Three
		el.emit('timeupdate');
		expect(p.playing).toBe(false);
		expect(p.sleep.kind).toBe('off');
		p.close();
	});

	it('remembers skip-silence on this device', () => {
		const p = new Player();
		p.setSkipSilence(true);
		expect(localStorage.getItem('fl.player.skipSilence')).toBe('true');
		expect(new Player().skipSilence).toBe(true);
		p.setSkipSilence(false);
		expect(new Player().skipSilence).toBe(false);
	});

	it('reports a book it could not open instead of looking empty', async () => {
		fakeFetch(() => json({ error: { message: 'nope' } }, 500));
		const p = new Player();
		await p.open(book(), false);
		expect(p.error).toBeTruthy();
		expect(p.book).toBeNull();
	});
});

describe('opening and saving under load', () => {
	it('plays the book opened last, even when an earlier one finishes loading after it', async () => {
		let releaseFirst!: () => void;
		const firstHeld = new Promise<void>((r) => (releaseFirst = r));
		const second = {
			...TRACKS,
			tracks: TRACKS.tracks.map((t) => ({
				...t,
				id: `b2-${t.id}`,
				stream_url: `/api/media/b2-${t.id}/stream`
			}))
		};
		fakeFetch(async ({ url, method }) => {
			if (method === 'PUT')
				return json({ kind: 'seconds', value: '0', seconds: 0, progress_pct: 0 });
			if (url.includes('/b1/')) await firstHeld;
			if (url.endsWith('/tracks')) return json(url.includes('/b2/') ? second : TRACKS);
			return json({ kind: 'seconds', value: '0', seconds: 0, progress_pct: 0 });
		});

		const p = new Player();
		const first = p.open(book(), false);
		await p.open(book({ id: 'b2', title: 'Tarzan of the Apes' }), false);
		releaseFirst();
		await first;

		expect(p.book?.id).toBe('b2');
		expect(p.tracks.map((t) => t.id)).toEqual(second.tracks.map((t) => t.id));
	});

	it('sends a place again when the server answered with an error rather than keeping it', async () => {
		serve(0);
		const p = new Player();
		await p.open(book(), false);

		let failing = true;
		puts = [];
		fakeFetch(({ url, method, body }) => {
			if (method !== 'PUT') return json({});
			puts.push({ url, body: body as Record<string, unknown> });
			return failing
				? json({ error: { message: 'The server is restarting.' } }, 503)
				: json({ kind: 'seconds', value: '120', seconds: 120, progress_pct: 40 });
		});

		p.seek(120);
		await vi.waitFor(() => expect(puts.length).toBe(1));
		failing = false;
		// The failed answer lands a moment after the request was recorded; the
		// place is sent again once it has.
		await vi.waitFor(async () => {
			await p.flush();
			expect(puts.length).toBe(2);
		});
		expect(puts[1].body.seconds).toBe(120);
	});
});

describe('signing out', () => {
	it('puts the book away, so nothing plays on and no place is saved into the next account', async () => {
		serve(0);
		await player.open(book(), false);
		player.seek(120);
		await vi.waitFor(() => expect(puts.length).toBeGreaterThan(0));

		await session.logout();

		expect(player.book).toBeNull();
		const n = puts.length;
		await player.flush(true);
		expect(puts.length).toBe(n);
	});
});

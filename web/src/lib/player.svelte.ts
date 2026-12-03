import { api, messageFor } from './api';
import type { Book } from './catalogue.svelte';
import { putPosition, type Position } from './position';
import { SilenceSkipper } from './silence';
import { SLEEP_OFF, minutesLeft, sleepDue, sleepIn, type Sleep } from './sleep';
import { recall, remember } from './stored';

export type Track = {
	id: string;
	ordinal: number;
	stream_url: string;
	/** Where this file begins in the BOOK. */
	start_seconds: number;
	duration_seconds: number;
	codec?: string;
	/** The file's bitrate, rounded; absent when the probe could not say. */
	bitrate_kbps?: number;
	size_bytes: number;
	/** An ebook file's format for the reader: epub, mobi, azw3 or pdf. */
	format?: string;
};

export type Chapter = {
	ordinal: number;
	title: string;
	start_seconds: number;
	end_seconds?: number;
};

type TracksResponse = { tracks: Track[]; chapters: Chapter[]; total_seconds: number };

/**
 * How far back to jump when resuming.
 *
 * You do not remember the sentence you were on. Five seconds is enough to
 * re-enter a paragraph and short enough not to feel like a rewind.
 */
const RESUME_REWIND_SECONDS = 5;

/**
 * How far back a pause steps.
 *
 * Whatever the audio goes out through takes a moment to wake when play is
 * pressed again, Bluetooth above all, and swallows the start of what it is
 * sent. A second back means the moment of the pause is heard twice rather than
 * lost. Done at the pause rather than the play, so a seek made while paused
 * simply goes where it was sent.
 */
const PAUSE_STEP_BACK_SECONDS = 1;

/** How often to tell the server where we are while playing. */
const SAVE_INTERVAL_MS = 10_000;

/**
 * Preload the next file only when it is small enough that doing so is free.
 *
 * A chapter-split rip's files are a few MB and preloading one removes the gap
 * at every boundary. A single 500 MB m4b has no boundary to smooth and
 * fetching it twice would be absurd — and that is exactly the shape where a
 * naive preload does the most damage.
 */
const PRELOAD_MAX_BYTES = 50 << 20;

const SPEED_KEY = 'fl.player.speed';
const SKIP_SILENCE_KEY = 'fl.player.skipSilence';

/** How often a sleep countdown is read: its minutes, and whether it has come. */
const SLEEP_TICK_MS = 1_000;

function readSpeed(): number {
	// Range-checked: a corrupted value that reaches playbackRate throws and
	// leaves the player dead rather than slow.
	const v = Number(recall(SPEED_KEY));
	return v >= 0.5 && v <= 3 ? v : 1;
}

function writeSpeed(v: number) {
	remember(SPEED_KEY, String(v));
}

function readSkipSilence(): boolean {
	return recall(SKIP_SILENCE_KEY) === 'true';
}

/** What a file is, as the Android player says it: "MP3 · 64 kbps"; empty when unknown. */
export function quality(track: Track | null): string {
	if (!track) return '';
	const parts = [
		track.codec?.toUpperCase(),
		track.bitrate_kbps ? `${track.bitrate_kbps} kbps` : ''
	];
	return parts.filter(Boolean).join(' · ');
}

export function clock(seconds: number): string {
	if (!Number.isFinite(seconds) || seconds < 0) return '0:00';
	const total = Math.floor(seconds);
	const h = Math.floor(total / 3600);
	const m = Math.floor((total % 3600) / 60);
	const s = total % 60;
	const mm = h > 0 ? String(m).padStart(2, '0') : String(m);
	return `${h > 0 ? `${h}:` : ''}${mm}:${String(s).padStart(2, '0')}`;
}

/**
 * ONE BOOK, MANY FILES, ONE TIMELINE.
 *
 * Every position this class exposes is seconds from the start of the BOOK, not
 * of a file. A 416-file chapter-split rip and a single m4b present the same
 * scrubber, and `reading_positions` stores the same number for both.
 *
 * The mapping from a book-position to (track, offset) comes from the cumulative
 * durations the server computed — and is CORRECTED against each file's real
 * duration as it loads, because the scanner's probe can be a few hundred
 * milliseconds out per file and 416 of those is minutes of accumulated drift.
 */
export class Player {
	book = $state<Book | null>(null);
	tracks = $state<Track[]>([]);
	chapters = $state<Chapter[]>([]);
	total = $state(0);
	/** Seconds into the book. */
	position = $state(0);
	index = $state(0);
	playing = $state(false);
	loading = $state(false);
	error = $state('');
	speed = $state(1);
	/** When the player stops by itself. Kept from one book to the next
	 *  when it is a countdown; the end of a chapter belongs to its book. */
	sleep = $state<Sleep>(SLEEP_OFF);
	/** The elapsed-time clock as last read, so the minutes left stay current. */
	sleepNow = $state(0);
	/** Hurry through quiet stretches; kept on this device, as speed is. */
	skipSilence = $state(readSkipSilence());

	/** The elapsed-time clock: a change of the wall clock does not move it. */
	now: () => number = () => performance.now();

	private audio: HTMLAudioElement | null = null;
	private preloaded: HTMLAudioElement | null = null;
	private saveTimer: ReturnType<typeof setInterval> | null = null;
	private sleepTimer: ReturnType<typeof setInterval> | null = null;
	private skipper: SilenceSkipper | null = null;
	/** The last position actually sent, so a paused player stops re-sending it. */
	private saved = -1;
	/** Whether the last save sent was a stop, so a pause right after a timed
	 *  save at the same second still says "stopped" once. */
	private savedStop = false;
	/**
	 * Which open is the current one. Opening a book waits on the network, and
	 * a second book opened meanwhile, or the player put away, must win even if
	 * the first one's answers arrive last: otherwise the bar shows one book
	 * while the other plays, and its place is saved as the wrong book's.
	 */
	private opening = 0;

	get track(): Track | null {
		return this.tracks[this.index] ?? null;
	}

	get chapter(): Chapter | null {
		let found: Chapter | null = null;
		for (const c of this.chapters) {
			if (c.start_seconds <= this.position + 0.001) found = c;
			else break;
		}
		return found;
	}

	/** Minutes left on a countdown, rounded up; null when there is none. */
	get sleepMinutes(): number | null {
		return minutesLeft(this.sleep, this.sleepNow);
	}

	get progressPct(): number {
		return this.total > 0 ? Math.min(100, (this.position / this.total) * 100) : 0;
	}

	/** Load a book and, unless told otherwise, start playing it. */
	async open(book: Book, autoplay = true) {
		if (this.book?.id === book.id) {
			if (autoplay) this.play();
			return;
		}
		const ticket = ++this.opening;
		await this.flush(true);
		if (ticket !== this.opening) return;
		this.stopAudio();
		if (this.sleep.kind === 'chapter') this.setSleep(SLEEP_OFF);

		this.book = book;
		this.loading = true;
		this.error = '';
		this.tracks = [];
		this.chapters = [];
		this.position = 0;
		this.index = 0;
		this.speed = readSpeed();

		try {
			const [t, p] = await Promise.all([
				api.get<TracksResponse>(`/api/books/${book.id}/tracks`),
				api.get<Position>(`/api/books/${book.id}/position`)
			]);
			if (ticket !== this.opening) return;
			this.tracks = t.tracks;
			this.chapters = t.chapters ?? [];
			this.total = t.total_seconds;

			// Back a few seconds, and never past the start.
			const resume = Math.max(0, (p.seconds || 0) - RESUME_REWIND_SECONDS);
			this.saved = p.seconds || 0;
			this.load(resume, autoplay);
		} catch (err) {
			if (ticket !== this.opening) return;
			this.error = messageFor(err, 'Could not open that book.');
			this.book = null;
		} finally {
			if (ticket === this.opening) this.loading = false;
		}
	}

	/** Point the audio element at whichever file holds this book-position. */
	private load(seconds: number, autoplay: boolean) {
		const i = this.trackIndexAt(seconds);
		const t = this.tracks[i];
		if (!t) {
			this.error = 'That book has no playable files.';
			return;
		}
		this.index = i;
		this.position = seconds;

		const el = this.element();
		const offset = Math.max(0, seconds - t.start_seconds);
		if (this.preloaded && this.preloaded.src.endsWith(t.stream_url)) {
			// Already fetched by the preloader; adopting it is what makes a
			// chapter boundary seamless.
			this.preloaded = null;
		}
		el.src = t.stream_url;
		el.playbackRate = this.speed;
		el.currentTime = offset;
		if (autoplay) void this.play();
	}

	private element(): HTMLAudioElement {
		if (this.audio) return this.audio;
		const el = new Audio();
		el.preload = 'auto';

		el.addEventListener('loadedmetadata', () => {
			// THE DRIFT CORRECTION. The probe's duration and the decoder's can
			// differ by a few hundred milliseconds, and over hundreds of files
			// that compounds into minutes — a chapter menu that lands further
			// out with every entry.
			this.correctDuration(this.index, el.duration);
			// Setting currentTime before metadata arrives is silently ignored
			// by some browsers, so re-apply the intended offset once it has.
			const t = this.tracks[this.index];
			if (t) {
				const want = Math.max(0, this.position - t.start_seconds);
				if (Math.abs(el.currentTime - want) > 0.5) el.currentTime = want;
			}
		});
		el.addEventListener('timeupdate', () => {
			const t = this.tracks[this.index];
			if (!t) return;
			this.position = t.start_seconds + el.currentTime;
			this.maybePreloadNext();
			this.checkSleep();
		});
		el.addEventListener('ended', () => {
			if (this.index + 1 < this.tracks.length) {
				this.load(this.tracks[this.index + 1].start_seconds, true);
			} else {
				this.playing = false;
				void this.flush(true);
			}
		});
		el.addEventListener('play', () => {
			this.playing = true;
			this.startSaving();
		});
		el.addEventListener('pause', () => {
			this.playing = false;
			this.stopSaving();
			// Not at a file's end, which plays on into the next, nor for a player being put away.
			if (el === this.audio && !el.ended) this.stepBack(el);
			void this.flush(true);
		});
		el.addEventListener('error', () => {
			this.playing = false;
			this.error = 'That file could not be played.';
		});

		this.audio = el;
		if (this.skipSilence) this.listenForSilence();
		return el;
	}

	/** Back a second, within the file: at a file's very start it stays put, which in a chapter-split rip is a chapter's start anyway. */
	private stepBack(el: HTMLAudioElement) {
		const t = this.tracks[this.index];
		if (!t) return;
		el.currentTime = Math.max(0, el.currentTime - PAUSE_STEP_BACK_SECONDS);
		this.position = t.start_seconds + el.currentTime;
	}

	/**
	 * Rewrites one track's duration and every offset after it.
	 *
	 * Only for a difference worth caring about: applying every 20 ms wobble
	 * would rewrite the whole array on each track change for no benefit.
	 */
	private correctDuration(i: number, actual: number) {
		const t = this.tracks[i];
		if (!t || !Number.isFinite(actual) || actual <= 0) return;
		if (Math.abs(actual - t.duration_seconds) < 0.5) return;

		const next = [...this.tracks];
		next[i] = { ...t, duration_seconds: actual };
		let at = next[i].start_seconds + actual;
		for (let k = i + 1; k < next.length; k++) {
			next[k] = { ...next[k], start_seconds: at };
			at += next[k].duration_seconds;
		}
		this.tracks = next;
		this.total = at;
	}

	private trackIndexAt(seconds: number): number {
		for (let i = this.tracks.length - 1; i >= 0; i--) {
			if (seconds >= this.tracks[i].start_seconds - 0.001) return i;
		}
		return 0;
	}

	private maybePreloadNext() {
		const t = this.tracks[this.index];
		const next = this.tracks[this.index + 1];
		if (!t || !next || this.preloaded) return;
		if (next.size_bytes > PRELOAD_MAX_BYTES) return;
		const remaining = t.start_seconds + t.duration_seconds - this.position;
		if (remaining > 30) return;

		const el = new Audio();
		el.preload = 'auto';
		el.src = next.stream_url;
		this.preloaded = el;
	}

	// ---------- transport ----------

	async play() {
		// Before the await, while this is still the press that asked for it:
		// that press is what lets the browser run the audio context.
		const el = this.element();
		this.skipper?.wake();
		try {
			await el.play();
		} catch {
			// Autoplay refused until the page has been interacted with. Not an
			// error worth showing: the next click works.
			this.playing = false;
		}
	}

	pause() {
		this.audio?.pause();
	}

	toggle() {
		if (this.playing) this.pause();
		else void this.play();
	}

	/** Seek to a position in the BOOK. */
	seek(seconds: number) {
		const target = Math.max(0, Math.min(seconds, this.total));
		const i = this.trackIndexAt(target);
		if (i !== this.index) {
			this.load(target, this.playing);
		} else if (this.audio) {
			const t = this.tracks[i];
			this.audio.currentTime = Math.max(0, target - t.start_seconds);
			this.position = target;
		}
		void this.flush();
	}

	skip(delta: number) {
		this.seek(this.position + delta);
	}

	/** Jump to the start of the chapter before or after this one. */
	jumpChapter(direction: -1 | 1) {
		if (this.chapters.length === 0) {
			this.skip(direction * 60);
			return;
		}
		const here = this.chapter;
		if (direction < 0) {
			// Within the first few seconds, go to the previous chapter;
			// otherwise back to the start of this one, which is what every
			// physical transport control does.
			if (here && this.position - here.start_seconds > 3) {
				this.seek(here.start_seconds);
				return;
			}
			const prev = [...this.chapters]
				.reverse()
				.find((c) => c.start_seconds < (here?.start_seconds ?? 0));
			this.seek(prev ? prev.start_seconds : 0);
			return;
		}
		const nextCh = this.chapters.find((c) => c.start_seconds > this.position + 0.001);
		this.seek(nextCh ? nextCh.start_seconds : this.total);
	}

	setSpeed(v: number) {
		this.speed = v;
		writeSpeed(v);
		if (this.audio) this.audio.playbackRate = v;
	}

	/** Hurry through quiet stretches, or stop doing so. */
	setSkipSilence(on: boolean) {
		this.skipSilence = on;
		remember(SKIP_SILENCE_KEY, String(on));
		if (on) this.listenForSilence();
		else this.skipper?.stop();
	}

	private listenForSilence() {
		if (!this.audio) return;
		this.skipper ??= SilenceSkipper.attach(this.audio, () => this.speed);
		this.skipper?.start();
	}

	// ---------- sleep ----------

	/** Stops after `minutes`; zero turns the timer off. */
	sleepIn(minutes: number) {
		this.setSleep(sleepIn(minutes, this.now()));
	}

	/** Stops when this chapter gives way to the next. */
	sleepAtChapterEnd() {
		const here = this.chapter;
		if (here) this.setSleep({ kind: 'chapter', chapterStart: here.start_seconds });
	}

	private setSleep(sleep: Sleep) {
		this.sleep = sleep;
		this.sleepNow = this.now();
		if (this.sleepTimer) clearInterval(this.sleepTimer);
		this.sleepTimer = null;
		// Only a countdown needs the clock read; the end of a chapter is seen
		// as the position moves.
		if (sleep.kind === 'at') {
			this.sleepTimer = setInterval(() => {
				this.sleepNow = this.now();
				this.checkSleep();
			}, SLEEP_TICK_MS);
		}
	}

	/** Pauses, once, when the timer has come — counting on while paused, as the phone's does. */
	private checkSleep() {
		if (!sleepDue(this.sleep, this.now(), this.chapter?.start_seconds ?? null)) return;
		this.setSleep(SLEEP_OFF);
		this.pause();
	}

	close() {
		this.opening++;
		void this.flush(true);
		this.stopAudio();
		this.setSleep(SLEEP_OFF);
		this.book = null;
		this.loading = false;
		this.tracks = [];
		this.chapters = [];
		this.position = 0;
		this.total = 0;
	}

	private stopAudio() {
		this.stopSaving();
		const el = this.audio;
		// Let go first, so the pause this causes is not taken for one a person asked for.
		this.audio = null;
		if (el) {
			el.pause();
			el.removeAttribute('src');
			el.load();
		}
		this.skipper?.detach();
		this.skipper = null;
		this.preloaded = null;
		this.playing = false;
	}

	// ---------- saving ----------

	private startSaving() {
		if (this.saveTimer) return;
		this.saveTimer = setInterval(() => void this.flush(), SAVE_INTERVAL_MS);
	}

	private stopSaving() {
		if (this.saveTimer) {
			clearInterval(this.saveTimer);
			this.saveTimer = null;
		}
	}

	/**
	 * Send the current position, unless it is the one already sent.
	 *
	 * A PUT per `timeupdate` would be four writes a second per listener, so
	 * this is called on a timer and at every event that ends a stretch of
	 * playing: pause, seek, track change, and the page going away
	 * (putPosition says how the last one lands).
	 */
	async flush(stopped = false) {
		const b = this.book;
		if (!b || this.total <= 0) return;
		const moved = Math.abs(this.position - this.saved) >= 1;
		// Unmoved is still worth one send when it ends a stretch of listening:
		// the stop is what sends the reader's progress to Hardcover at once.
		if (!moved && !(stopped && !this.savedStop)) return;
		const seconds = this.position;
		this.saved = seconds;
		this.savedStop = stopped;

		try {
			await putPosition(b.id, {
				seconds,
				progress_pct: this.progressPct,
				label: this.chapter?.title,
				stopped
			});
		} catch {
			// Losing a position write is a few seconds of re-listening, not a
			// failure worth interrupting playback for. The next flush retries.
			this.saved = -1;
			this.savedStop = false;
		}
	}
}

/**
 * The one player.
 *
 * A module singleton because the whole point is that it survives navigation:
 * a player that stops when you click a different book is not a player.
 */
export const player = new Player();

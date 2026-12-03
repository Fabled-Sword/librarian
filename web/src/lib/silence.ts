// SKIP SILENCE for the web player.
//
// The phone has Media3's, which cuts silence out of the decoded stream. A
// browser gives no such hook into an <audio> element's decoding, so this one
// LISTENS instead: the element plays through a Web Audio analyser, and while
// what is coming out has been quiet for a moment the element is hurried, then
// set back to the listener's speed the instant speech returns. Nothing is
// skipped by guessing ahead, so no word can be lost to a wrong guess; the
// cost is a few tens of milliseconds of hurried onset, which is inaudible
// against a sentence's start.
//
// These are tuning values for speech, not settings: no install has a reason
// to want a different notion of "quiet" than another.

/** Below this RMS level (about -40 dBFS) a moment is quiet: room tone in a
 *  studio narration sits well under it, and speech well over. */
const QUIET_LEVEL = 0.01;

/** How long it has to stay quiet before hurrying. The gaps between words are
 *  shorter, so ordinary speech is never touched; the pauses between
 *  sentences and paragraphs are longer. */
const QUIET_HOLD_MS = 200;

/** The speed a quiet stretch plays at. Firefox mutes an element above 4×. */
const HURRY_RATE = 4;

/** How often the level is read. */
const LISTEN_MS = 25;

/** Whether a stretch of quiet has gone on long enough to hurry through. */
export class QuietGate {
	private quietSince: number | null = null;

	/** Given how loud the last moment was, and when, whether to hurry now. */
	hurry(level: number, atMs: number): boolean {
		if (level >= QUIET_LEVEL) {
			this.quietSince = null;
			return false;
		}
		this.quietSince ??= atMs;
		return atMs - this.quietSince >= QUIET_HOLD_MS;
	}
}

/** The speed to play at: the listener's own, or quicker through a quiet stretch. */
export function rateFor(speed: number, hurry: boolean): number {
	return hurry ? Math.max(speed, HURRY_RATE) : speed;
}

/** The RMS level of one window of samples. */
export function levelOf(samples: Float32Array): number {
	let sum = 0;
	for (const s of samples) sum += s * s;
	return samples.length > 0 ? Math.sqrt(sum / samples.length) : 0;
}

/** Whether this browser can do it at all; the control is not shown where it cannot. */
export function silenceSkippable(): boolean {
	return typeof window !== 'undefined' && typeof window.AudioContext === 'function';
}

// One context for the page. An element can be wired into a context only once,
// and the player makes a new element for each book, so each gets its own
// source node on this shared context.
let context: AudioContext | null = null;

/**
 * Listens to one audio element and hurries it through quiet stretches.
 *
 * WIRED ONLY ONCE SOMEONE TURNS IT ON. Once an element plays through Web
 * Audio its sound reaches the speakers only while the context runs, and a
 * browser holds a context suspended until the page has been pressed. So the
 * player wires an element only when skip-silence is on, and asks for the
 * context to run from the presses that start playback.
 */
export class SilenceSkipper {
	private readonly gate = new QuietGate();
	private readonly samples: Float32Array<ArrayBuffer>;
	private timer: ReturnType<typeof setInterval> | null = null;
	private hurrying = false;

	private constructor(
		private readonly el: HTMLAudioElement,
		private readonly source: MediaElementAudioSourceNode,
		private readonly analyser: AnalyserNode,
		private readonly speed: () => number
	) {
		this.samples = new Float32Array(analyser.fftSize);
	}

	/** Wires `el` through the analyser; null where the browser cannot. */
	static attach(el: HTMLAudioElement, speed: () => number): SilenceSkipper | null {
		if (!silenceSkippable()) return null;
		try {
			context ??= new AudioContext();
			const source = context.createMediaElementSource(el);
			const analyser = context.createAnalyser();
			analyser.fftSize = 1024;
			source.connect(analyser);
			analyser.connect(context.destination);
			return new SilenceSkipper(el, source, analyser, speed);
		} catch {
			return null;
		}
	}

	/** Asks the context to run. Called from a press, which is what lets it. */
	wake() {
		if (context?.state === 'suspended') void context.resume().catch(() => {});
	}

	/** Starts listening. */
	start() {
		this.wake();
		this.timer ??= setInterval(() => this.listen(), LISTEN_MS);
	}

	/** Stops listening, and puts the listener's speed back. */
	stop() {
		if (this.timer) clearInterval(this.timer);
		this.timer = null;
		this.set(false);
	}

	/** Stops, and lets go of the element, which is being thrown away. */
	detach() {
		this.stop();
		try {
			this.source.disconnect();
			this.analyser.disconnect();
		} catch {
			/* already gone with its element */
		}
	}

	private listen() {
		// A paused element is silent, which is not a quiet stretch to hurry.
		if (this.el.paused) return;
		this.analyser.getFloatTimeDomainData(this.samples);
		this.set(this.gate.hurry(levelOf(this.samples), performance.now()));
	}

	private set(hurry: boolean) {
		if (hurry === this.hurrying) return;
		this.hurrying = hurry;
		this.el.playbackRate = rateFor(this.speed(), hurry);
	}
}

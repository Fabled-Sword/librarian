import { api, messageFor, type Page } from '#lib/api.ts';
import { count } from '#lib/format.ts';

/**
 * The answer to pressing Scan while the service is busy: the folder is wanted
 * and the scheduler starts it as the slot frees. One field tells it from a
 * started scan, so neither side depends on the status code.
 */
export type Queued = { queued: true; root_folder_id: string; mode: string };

export function isQueued(res: unknown): res is Queued {
	return !!res && typeof res === 'object' && (res as Queued).queued === true;
}

/** One directory the walk could not read. */
export type ScanError = { dir: string; error: string };

/** A scan, as /api/scans returns one. */
export type Scan = {
	id: string;
	root_folder_id: string;
	library_id: string;
	root_path?: string;
	library_name?: string;
	/** running | succeeded | failed | cancelled */
	state: string;
	/** incremental | full */
	mode: string;
	/** The folders a walk of part of the root took; absent for the whole root. */
	paths?: string[];
	files_seen: number;
	directories: number;
	confirmed: number;
	needs_review: number;
	skipped: number;
	proposals: number;
	/** Known files this scan did not find on disk. Never deleted, only counted. */
	vanished: number;
	/**
	 * Books this scan RE-DECIDED in place, and books it left alone because a
	 * person had answered them.
	 *
	 * Only a full rescan re-derives, so `rederived` is 0 on every incremental
	 * one — which is exactly why it is on the row. It is the number that tells
	 * "the scan found nothing to change" apart from "the scan was never going
	 * to change anything", and those two look identical without it.
	 */
	rederived: number;
	held_by_human: number;
	errors: ScanError[];
	error?: string;
	started_at: string;
	finished_at?: string;
};

/**
 * How often a running scan is re-read.
 *
 * Polling rather than SSE, deliberately: a scan is minutes to hours, the server
 * throttles its own progress writes to every two seconds, and a poll cannot
 * leak a connection or wedge behind a proxy that buffers. Revisit if a scan
 * ever needs sub-second feedback, which it does not.
 */
const POLL_MS = 5000;

/**
 * Tracks the latest scan per root folder and keeps it fresh while one runs.
 *
 * The server is the authority throughout — this never infers that a scan
 * finished, it re-reads and believes what comes back.
 */
export class ScanTracker {
	byRoot = $state<Record<string, Scan>>({});
	error = $state('');
	/** Root folder ids with a start/cancel request in flight. */
	busy = $state<Record<string, boolean>>({});
	/**
	 * Folders queued by THIS page's presses, and the mode each will run in.
	 *
	 * The server is still the authority — root_folders.rescan_queued is
	 * computed from the scheduler's own predicate — but the folder list is not
	 * re-read on a press, so without this the row would say nothing until the
	 * next load and the press would look ignored.
	 */
	queued = $state<Record<string, string>>({});

	#timer: ReturnType<typeof setTimeout> | undefined;
	#stopped = false;

	anyRunning(): boolean {
		return Object.values(this.byRoot).some((s) => s.state === 'running');
	}

	for(rootID: string): Scan | undefined {
		return this.byRoot[rootID];
	}

	async load() {
		const page = await api.get<Page<Scan>>('/api/scans');
		const next: Record<string, Scan> = {};
		for (const s of page.items) next[s.root_folder_id] = s;
		this.byRoot = next;
		// A queue this page remembered is forgotten once the scan it was
		// waiting for is under way or done: the row it came back on says so.
		for (const rootID of Object.keys(this.queued)) {
			if (next[rootID]?.state === 'running') delete this.queued[rootID];
		}
	}

	/** Load once and keep polling while anything is running. */
	async watch() {
		this.#stopped = false;
		try {
			await this.load();
			this.error = '';
		} catch (err) {
			this.error = messageFor(err, 'Could not load the scan history.');
		} finally {
			this.#schedule();
		}
	}

	stop() {
		this.#stopped = true;
		clearTimeout(this.#timer);
		this.#timer = undefined;
	}

	#schedule() {
		if (this.#stopped) return;
		clearTimeout(this.#timer);
		this.#timer = setTimeout(() => void this.#tick(), POLL_MS);
	}

	// The next tick is armed in a `finally`, never after the work.
	// A poll that throws — the server restarting mid-scan is the ordinary case —
	// must not be the end of the updates, or the UI sits on a stale "running"
	// forever with no way back short of a reload.
	async #tick() {
		try {
			if (this.anyRunning()) {
				await this.load();
				this.error = '';
			}
		} catch (err) {
			this.error = messageFor(err, 'Lost track of the scan.');
		} finally {
			this.#schedule();
		}
	}

	async start(rootID: string, mode: 'incremental' | 'full' = 'incremental') {
		if (this.busy[rootID]) return;
		this.busy[rootID] = true;
		this.error = '';
		try {
			const res = await api.post<Scan | Queued>(
				`/api/root-folders/${rootID}/scan?mode=${mode}`,
				{}
			);
			// A busy service queues the folder instead of refusing it, and a
			// queued scan has no row to watch yet — so it is remembered here
			// until the folder list comes back carrying rescan_queued.
			if (isQueued(res)) {
				this.queued[rootID] = res.mode === 'full' ? 'full' : 'incremental';
				return;
			}
			this.byRoot[rootID] = res;
			delete this.queued[rootID];
			this.#schedule();
		} catch (err) {
			this.error = messageFor(err, 'Could not start the scan.');
		} finally {
			this.busy[rootID] = false;
		}
	}

	/**
	 * Start a scan of every scannable folder in one library.
	 *
	 * The library is the unit an operator thinks in — "scan my audiobooks" —
	 * and a library almost always has exactly one folder, so making them pick
	 * the folder first was asking a question with one answer.
	 *
	 * Keyed on the LIBRARY for the busy flag and on each returned scan's own
	 * root for the results, because the server may start several and may
	 * refuse some: a partial start is the normal outcome when one folder is
	 * already running.
	 */
	async startLibrary(libraryID: string, mode: 'incremental' | 'full' = 'incremental') {
		if (this.busy[libraryID]) return;
		this.busy[libraryID] = true;
		this.error = '';
		try {
			const page = await api.post<{ items: Scan[]; queued?: string[] }>(
				`/api/libraries/${libraryID}/scan?mode=${mode}`,
				{}
			);
			for (const started of page.items ?? []) {
				this.byRoot[started.root_folder_id] = started;
				delete this.queued[started.root_folder_id];
			}
			for (const rootID of page.queued ?? []) {
				this.queued[rootID] = mode;
			}
			this.#schedule();
		} catch (err) {
			this.error = messageFor(err, 'Could not start the scan.');
		} finally {
			this.busy[libraryID] = false;
		}
	}

	async cancel(scan: Scan) {
		const rootID = scan.root_folder_id;
		if (this.busy[rootID]) return;
		this.busy[rootID] = true;
		this.error = '';
		try {
			this.byRoot[rootID] = await api.del<Scan>(`/api/scans/${scan.id}`);
		} catch (err) {
			// Most often "not running any more", which is a race the operator
			// lost rather than a failure: re-read and show what actually
			// happened instead of an error about a scan that just finished.
			this.error = messageFor(err, 'Could not stop the scan.');
			try {
				await this.load();
			} catch {
				/* the message above already says enough */
			}
		} finally {
			this.busy[rootID] = false;
		}
	}
}

/**
 * What kind of walk this is, said first. A walk of only some folders (after
 * filing, say) is named as one, so it is never read as the whole library
 * having been looked at.
 */
function walkOf(scan: Scan, full: string, quick: string): string {
	const folders = scan.paths?.length ?? 0;
	if (folders > 0) {
		const verb = scan.state === 'running' ? 'Scanning' : 'Scanned';
		return `${verb} ${count(folders, 'new folder')}`;
	}
	return scan.mode === 'full' ? full : quick;
}

/** A scan's outcome, in one line, for someone who is not watching it. */
export function summarise(scan: Scan): string {
	if (scan.state === 'running') {
		// FILES first, because it is the only number that moves during the walk
		// — and the walk is where a scan spends hours. Leading with folders (or
		// with books, which stay at zero until the walk finishes entirely) is
		// what made a working scan look frozen.
		const files = scan.files_seen ?? 0;
		// The mode leads here too. A full rescan takes hours where a quick one
		// takes a minute, and an operator watching a progress line deserves to
		// know which of those they are watching before they decide to wait.
		const what = walkOf(scan, 'Full rescan', 'Scanning');
		if (scan.confirmed > 0) {
			return `${what}… ${count(files, 'file')} read · ${count(scan.confirmed, 'book')} so far`;
		}
		if (files > 0) {
			return `${what}: reading ${count(files, 'file')} across ${count(scan.directories, 'folder')}…`;
		}
		return `${what}: starting…`;
	}
	if (scan.state === 'failed') return scan.error || 'The scan failed.';
	if (scan.state === 'cancelled') return 'Stopped.';

	// THE MODE FIRST, and on both modes rather than only the expensive one.
	//
	// A full scan is the only one that re-decides a catalogued book, and the
	// counts look the same either way, so naming only the expensive mode would
	// leave a person unable to tell from the finished row what they just ran.
	const parts = [walkOf(scan, 'Full rescan', 'Quick scan'), count(scan.confirmed, 'book')];
	// What the re-derive actually did. Zero is not printed, and on a quick scan
	// it is always zero — the absence of this phrase is itself the answer to
	// "why did nothing change".
	if (scan.rederived > 0) parts.push(`${scan.rederived} re-decided`);
	// Never folded in with the re-decided count. These are the books a person
	// answered, and the scan declining to overrule them is the feature.
	if (scan.held_by_human > 0) parts.push(`${scan.held_by_human} left as you answered`);
	if (scan.needs_review > 0) parts.push(`${scan.needs_review} need review`);
	if (scan.skipped > 0) parts.push(`${scan.skipped} skipped`);
	if (scan.errors.length > 0) parts.push(`${scan.errors.length} unreadable`);
	// Worth surfacing loudly: files disappearing is either a deliberate tidy-up
	// or a mount that did not come back, and only the operator knows which.
	if (scan.vanished > 0) parts.push(`${scan.vanished} missing`);
	return parts.join(' · ');
}

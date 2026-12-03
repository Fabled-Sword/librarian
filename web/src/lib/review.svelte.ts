import { api, messageFor, type Page } from '#lib/api.ts';
import { Paged } from '#lib/paged.svelte.ts';
// The verdict vocabulary is shared with the release-matching surface:
// one engine's "Disagrees" must read as the other's.
import { humanise, type Signal } from '#lib/signals.ts';
import { count } from '#lib/format.ts';

/**
 * What the engine wrote to book_groupings.signals.
 *
 * TYPED, so the decision is legible: a generic flattener would print every
 * check as one semicolon-separated paragraph with the single dissent buried
 * in the middle of it.
 *
 * The shape is written by signalsJSON in internal/ingest/convert.go and has a
 * struct on the other side. `signals[]` still carries whatever names the
 * engine grew: an unknown one renders under its own humanised name rather
 * than disappearing.
 */
export type GroupingSignals = {
	confidence?: number;
	evidence_weight?: number;
	floor_applied?: boolean;
	/** The check that settled it alone. Its presence IS the message. */
	vetoed_by?: string;
	file_count?: number;
	signals?: Signal[];
};

/** A grouping the engine was not confident enough to confirm on its own. */
export type ReviewGrouping = {
	id: string;
	edition_id: string;
	library_id: string;
	title: string;
	format: string;
	status: string;
	confidence?: number;
	signals?: GroupingSignals;
};

/** The two answers to "is this one book?", in consequences rather than jargon. */
export const GROUPING_ANSWERS = {
	yes: 'one_book',
	no: 'not_one_book'
} as const;

/**
 * What each check is called on screen.
 *
 * The engine's names are its own — `runtime_cross_check` is precise and means
 * nothing to a reader being asked a yes/no question about their books.
 * Anything not listed falls back to its humanised name, so a new signal
 * appears rather than vanishing.
 */
const SIGNAL_LABELS: Record<string, string> = {
	release_naming: 'File names',
	album_consistency: 'Album tag',
	technical_profile: 'Encoding',
	runtime_cross_check: 'Total runtime',
	track_completeness: 'Track numbers',
	mtime_clustering: 'File dates',
	directory: 'Folder',
	embedded_title: 'Titles inside the files'
};

export function signalLabel(name: string): string {
	return SIGNAL_LABELS[name] ?? humanise(name);
}

/**
 * What a disagreeing check MEANS, as a headline.
 *
 * The engine's observation says what it measured; this says what it implies.
 * "416 files summing to 54.86h against a stated 8.49h" is the evidence, and a
 * reader still has to work out what to do about it — the headline is the
 * finding, and it is also the thing worth grouping the queue by.
 *
 * A headline states what was MEASURED, never a cause the check cannot
 * establish. "Several books in one folder" is only one of two readings; the
 * other, often the commoner, is a chapter list that covers only part of the
 * book. The card offers both and lets the reader decide.
 */
const DOUBT_HEADLINES: Record<string, string> = {
	release_naming: 'The files name different releases',
	runtime_cross_check: 'The audio is longer than the metadata claims',
	album_consistency: 'The files name different albums',
	technical_profile: 'The files were encoded differently',
	track_completeness: 'The track numbers do not add up',
	mtime_clustering: 'The files arrived at very different times',
	directory: 'The files are spread across folders',
	embedded_title: 'The files say they are different books'
};

/** Nothing disagreed — there simply was not much to go on. */
export const THIN_EVIDENCE = 'Not much to go on';

export type Doubt = {
	/** The finding, and the key the queue groups by. */
	headline: string;
	/** The engine's own measurement, verbatim. Empty when nothing dissented. */
	observation: string;
	/** Checks that agreed, and checks that had no data. */
	agreed: Signal[];
	silent: Signal[];
	/** Everything, for the disclosure — dissent first. */
	all: Signal[];
	fileCount: number;
	/**
	 * Where on disk this is, verbatim from the folder check.
	 *
	 * The card asks a question whose real answer is usually a filing job, and
	 * a reader cannot do a filing job without being told which folder. Taken
	 * from the signal rather than composed here, so "all files under X" and
	 * "spread across N folders" both come out true.
	 */
	location: string;
};

/**
 * The one question the card has to answer: why am I being asked?
 *
 * The heaviest dissent leads. A veto still wins outright when one is present —
 * it settled the grouping on its own, so burying it under a heavier-weighted
 * agreement would misreport the decision — but no signal vetoes today, and rows
 * carrying `vetoed_by` are older ones. With no dissent
 * at all the engine was not unsure, it was under-informed, and saying so is a
 * different message that wants a different answer from the reader.
 */
export function doubt(s?: GroupingSignals): Doubt {
	const all = s?.signals ?? [];
	const dissenting = all.filter((x) => x.verdict === 'dissent');
	// A TERNARY RATHER THAN `&&`, and the difference is not style. `&&` yields
	// the empty string when `vetoed_by` is `''`, and `''` is not nullish — so
	// `??` would not fall through, `lead` would be `''`, and a grouping with
	// real dissent would report THIN_EVIDENCE: "the engine was under-informed",
	// which is the opposite of what happened.
	//
	// It cannot happen from THIS server: `VetoedBy` carries `omitempty`
	// (`internal/ingest/convert.go`), so an empty veto is omitted and arrives
	// as `undefined`. That is the whole objection — the card reads correctly
	// only because of a struct tag in another package, and nothing here says
	// so. Found by turning the typecheck on.
	const vetoed = s?.vetoed_by ? dissenting.find((x) => x.name === s.vetoed_by) : undefined;
	const lead = vetoed ?? [...dissenting].sort((a, b) => b.weight - a.weight)[0];

	return {
		headline: lead ? (DOUBT_HEADLINES[lead.name] ?? signalLabel(lead.name)) : THIN_EVIDENCE,
		observation: lead?.observation ?? '',
		agreed: all.filter((x) => x.verdict === 'agree'),
		silent: all.filter((x) => x.verdict === 'silent'),
		// Dissent first: the disclosure is opened to check the finding, not to
		// read the checks in the order the engine happened to run them.
		all: [...dissenting, ...all.filter((x) => x.verdict !== 'dissent')],
		fileCount: s?.file_count ?? 0,
		location: all.find((x) => x.name === 'directory')?.observation ?? ''
	};
}

/**
 * "3 checks agreed · 1 had nothing to say" — the line under the finding.
 *
 * Counted rather than listed. Agreement is not why the reader is here, and six
 * agreeing observations spelled out is exactly the wall this replaced.
 */
export function corroboration(d: Doubt): string {
	const parts: string[] = [];
	if (d.agreed.length) {
		parts.push(count(d.agreed.length, 'check agrees', 'checks agree'));
	}
	if (d.silent.length) {
		parts.push(`${d.silent.length} had nothing to say`);
	}
	return parts.join(' · ');
}

export type ReviewSide = {
	grouping_id: string;
	edition_id: string;
	title: string;
	/**
	 * Where this half of the pair lives. Shown because a scan only withdraws a
	 * stale card for groupings it saw itself, so the library name is the
	 * answer to "which scan clears this?" — and on a cross-format pair it is what
	 * tells an audiobook from an ebook when both sides carry the same title.
	 */
	library_id: string;
	library_name: string;
};

/** "Are these two the same book?" */
export type ReviewPair = {
	id: string;
	proposed: string;
	confidence?: number;
	left: ReviewSide;
	right: ReviewSide;
	evidence?: Record<string, unknown>;
};

export type ReviewAlert = {
	id: string;
	library_id: string;
	entity_kind: string;
	entity_id: string;
	field_name: string;
	kind: string;
	severity: string;
	detail?: Record<string, unknown>;
	raised_at: string;
	/**
	 * The book this is about. Absent for an alert on a person or a series,
	 * which have no work to reach.
	 */
	book_title?: string;
	/** The copy's format, when the alert is about an edition. */
	book_format?: string;
};

/** An alert that has left the queue, and what became of it. */
export type ResolvedAlert = ReviewAlert & {
	/** dismissed | withdrawn | accepted | edited — the server's word for it. */
	resolution: string;
	resolved_at: string;
	/** The person who decided. Absent for a withdrawal, which no person made. */
	resolved_by?: string;
};

// What a person did, as a verb. Withdrawn is not here: it is not a person's
// decision and is said as a sentence of its own below.
const RESOLUTION_VERBS: Record<string, string> = {
	dismissed: 'Dismissed',
	accepted: 'Accepted',
	edited: 'Edited'
};

/**
 * What became of an alert, in a reader's words.
 *
 * A withdrawal is named as the scanner's, not left without a name — "Withdrawn"
 * alone reads as somebody's decision whose name went missing, and the whole
 * point of this history is to tell those two apart.
 */
export function resolutionLine(a: ResolvedAlert): string {
	if (a.resolution === 'withdrawn') {
		return 'Withdrawn by the scanner — what it reported stopped being true';
	}
	const verb = RESOLUTION_VERBS[a.resolution] ?? humanise(a.resolution || 'resolved');
	return a.resolved_by ? `${verb} by ${a.resolved_by}` : verb;
}

/**
 * The resolved-alert history, paged.
 *
 * Its own small store rather than a fourth queue on Review: a queue is what is
 * waiting for you and this is what already happened, and mixing them would put
 * finished business in front of a person looking for work.
 */
export class ResolvedAlerts extends Paged<ResolvedAlert> {
	protected failure = {
		first: 'Could not load the resolved alerts.',
		more: 'Could not load more.'
	};

	protected url(cursor: string): string {
		return cursor
			? `/api/review/alerts/resolved?page=${encodeURIComponent(cursor)}`
			: '/api/review/alerts/resolved';
	}
}

/**
 * What an alert MEANS, as a headline.
 *
 * A card led by `field_name || kind` over "misfiled_format · warning ·
 * edition" is three pieces of engine vocabulary and no statement of the
 * problem: a reader cannot answer a question posed in the schema's words.
 *
 * Every kind here is raised today except provider_disagreement, which is
 * listed so that a detector added for it reads as a sentence from the start
 * rather than as the humanised kind the fallback gives.
 */
const ALERT_HEADLINES: Record<string, string> = {
	misfiled_format: 'Filed in the wrong library',
	scan_warning: 'Something to look at',
	provider_disagreement: 'Two sources disagree',
	// Not `title_provenance_mismatch`, which is retired: comparing a
	// folder's title against a file's title cannot tell a series folder from a
	// wrong book, and was wrong four times in six. The author is what a wrong
	// book actually changes.
	author_provenance_mismatch: 'This file is by a different author',
	// The file against the RECORD, not the folder, and only by the same
	// author with tiered title agreement — the comparison above was
	// retired for reading a series folder as a wrong book.
	catalogue_mismatch: 'The file names a different book',
	split_directory: 'One folder holds two books',
	catalogue_held: 'Its parts need joining first',
	catalogue_short: 'May be one part of a book'
};

export function alertHeadline(kind: string): string {
	return ALERT_HEADLINES[kind] ?? humanise(kind);
}

/**
 * What a scan_warning SAYS, by its field — the generic kind carries several
 * unrelated claims, each in its own slot, and "Something to look at"
 * over all of them is the flat list the walk asked to split.
 * Keyed by the field before any colon: identifier:isbn13 is one identifier
 * claim among several schemes.
 */
const SCAN_WARNING_HEADLINES: Record<string, string> = {
	identifier: 'An identifier already names another book',
	unplayable: 'Files with no audio that can be read',
	reconciliation: 'A merge waits because it has reading history',
	grouping_members: 'Files appeared beside a decided book',
	folders: 'A folder holds a copy of this book',
	language: 'The language does not match the library'
};

/** Each queue's heading, in the index and over the queue. */
export const QUEUE_TITLES: Record<QueueName, string> = {
	groupings: 'Is this one book?',
	pairs: 'Are these the same book?',
	flags: 'You marked these as wrong',
	alerts: 'Things to look at'
};

/**
 * A queue gathered by WHY rather than left as one flat list, the biggest
 * finding first: it is the one worth fixing at the source.
 *
 * Dozens of cards that each need reading individually is not a queue, it is a
 * transcript. Grouped, the same cards become four or five findings with counts
 * — and a reader can see at a glance that forty of them are one problem
 * with the library's filing rather than forty separate judgements. The
 * groupings by their doubt, the alerts by what each says.
 */
export function findings<T>(
	items: T[],
	headlineOf: (item: T) => string
): { headline: string; items: T[] }[] {
	const map = new Map<string, T[]>();
	for (const item of items) {
		const key = headlineOf(item);
		const list = map.get(key);
		if (list) list.push(item);
		else map.set(key, [item]);
	}
	return [...map.entries()]
		.map(([headline, items]) => ({ headline, items }))
		.sort((a, b) => b.items.length - a.items.length);
}

/** The heading an alert is gathered under in the queue. */
export function alertGroup(a: { kind: string; field_name: string }): string {
	if (a.kind === 'scan_warning') {
		const said = SCAN_WARNING_HEADLINES[a.field_name.split(':')[0]];
		if (said) return said;
	}
	return alertHeadline(a.kind);
}

/**
 * The alert's own sentence, when it has one.
 *
 * Scan-time alerts carry `{message, source}` and the message is written for a
 * person — it already says what happened and what to do. Rendering it through
 * evidenceRows turned that sentence into a "Message" row in a definition list
 * beside a "Source: scanner" row nobody needs.
 *
 * A structured alert (a provider disagreement, with a value per source) has no
 * message and still wants the table, so this returns empty and the card falls
 * back to evidenceRows.
 */
export function alertMessage(detail?: Record<string, unknown>): string {
	const m = detail?.message;
	return typeof m === 'string' ? m : '';
}

/** The rows worth tabling — everything except the sentence and its plumbing. */
export function alertEvidence(
	detail?: Record<string, unknown>
): { label: string; value: string }[] {
	if (!detail) return [];
	const rest = Object.fromEntries(
		Object.entries(detail).filter(([k]) => k !== 'message' && k !== 'source')
	);
	return evidenceRows(rest);
}

/** One file inside a grouping — the evidence behind "is this one book?". */
export type ReviewFile = {
	id: string;
	path: string;
	/** The library folder the file sits under, when the server knows it. */
	root?: string;
	ordinal: number;
	role: string;
	size_bytes?: number;
	duration_seconds?: number;
	codec?: string;
	bitrate?: number;
	/** What an ebook states about itself inside, read when the card asks. */
	stated?: { title?: string; authors?: string[]; isbn?: string; language?: string };
};

/**
 * `totals` is how much is OUTSTANDING; the three arrays are one page each.
 *
 * Optional so a client talking to an older server degrades to counting the
 * page rather than reading `undefined` and showing nothing.
 */
type QueueTotals = {
	groupings: number;
	pairs: number;
	alerts: number;
	flags: number;
	all: number;
};
type QueuePages = { groupings: number; pairs: number; alerts: number; flags: number };
export type QueueName = 'groupings' | 'pairs' | 'alerts' | 'flags';
type Queue = {
	groupings: ReviewGrouping[];
	pairs: ReviewPair[];
	alerts: ReviewAlert[];
	flags: DataFlag[];
	totals?: QueueTotals;
	page?: QueuePages;
};

/**
 * A record a PERSON marked as wrong — the one entry in this queue nobody's
 * engine raised.
 *
 * Every other correction surface asks you to supply the right answer. This one
 * does not, which is the whole point: a book whose title is visibly junk can be
 * marked without anybody knowing yet what it should say.
 */
export type DataFlag = {
	id: string;
	library_id: string;
	entity_kind: string;
	entity_id: string;
	/** Which field is wrong, or absent for "something about this record". */
	field_name?: string;
	note?: string;
	raised_by?: string;
	raised_at: string;
	/** Absent on a book with no work linked — itself a reason to flag one. */
	book_title?: string;
};

/**
 * The four answers, in consequences rather than jargon.
 *
 * `part_of` is the one where being wrong deletes half a book, so it says what
 * it will DO rather than naming a relation.
 */
export const RELATIONS = [
	{
		value: 'same',
		label: 'One recording, filed twice',
		blurb: 'The files join the survivor and the duplicate edition is removed. No audio is deleted.'
	},
	{
		value: 'part_of',
		label: 'Halves of one release',
		blurb:
			'The files are appended to the survivor in order. This is a JOIN — pick the side that comes FIRST.'
	},
	{
		value: 'variant',
		label: 'Different recordings of one book',
		blurb: 'Both editions stay. They stop being two separate books.'
	},
	{
		value: 'distinct',
		label: 'Unrelated',
		blurb: 'Nothing changes except the record that you said so.'
	}
];

export function relationLabel(value: string): string {
	return RELATIONS.find((r) => r.value === value)?.label ?? value;
}

/**
 * A count of what is waiting, shared with the nav.
 *
 * A module singleton rather than a fetch per component: the badge and the page
 * must never disagree about how many decisions are outstanding, and two
 * independent loaders would drift the moment one of them answered something.
 */
class Badge {
	count = $state(0);
	async refresh() {
		try {
			const q = await api.get<Queue>('/api/review');
			// The TOTALS, not the lengths. Each of the three lists is capped at
			// 50 server-side, so summing them read far more than was actually
			// waiting — and it could never fall, because
			// clearing the visible fifty only pulls the next fifty into the
			// same cap. A number that does not move when you work is worse
			// than no number.
			this.count = q.totals?.all ?? q.groupings.length + q.pairs.length + q.alerts.length;
		} catch {
			// A badge that cannot load is not worth an error message anywhere —
			// the page itself reports properly when it fails.
			this.count = 0;
		}
	}
}
export const badge = new Badge();

/** The review queue: read it, answer it. */
export class Review {
	/**
	 * How many are OUTSTANDING in each queue, which is not how many are on the
	 * page — each list is capped server-side. Zero until a load answers, and a
	 * page that shows more rows than its own total is a server that predates
	 * the field rather than a contradiction to render.
	 */
	flags = $state<DataFlag[]>([]);
	totals = $state<QueueTotals>({ groupings: 0, pairs: 0, alerts: 0, flags: 0, all: 0 });
	/** Which page of each queue is currently loaded. */
	page = $state<QueuePages>({ groupings: 0, pairs: 0, alerts: 0, flags: 0 });
	/** The queue currently fetching another page, so only its button goes busy. */
	loadingMore = $state<QueueName | ''>('');
	/**
	 * Why each queue's NEXT page failed, or ''. PER QUEUE, because three lists
	 * share this page: a groupings page that failed must not put an error under
	 * the pairs list too. Separate from `error`, which the page renders instead
	 * of all three.
	 */
	moreError = $state<Record<QueueName, string>>({
		groupings: '',
		pairs: '',
		alerts: '',
		flags: ''
	});
	groupings = $state<ReviewGrouping[]>([]);
	pairs = $state<ReviewPair[]>([]);
	alerts = $state<ReviewAlert[]>([]);
	loading = $state(true);
	error = $state('');
	/** Ids with a request in flight, so one answer cannot be sent twice. */
	busy = $state<Record<string, boolean>>({});
	/** Files behind a grouping, loaded only when its evidence is opened. */
	files = $state<Record<string, ReviewFile[]>>({});

	get total(): number {
		return this.groupings.length + this.pairs.length + this.alerts.length + this.flags.length;
	}

	get isEmpty(): boolean {
		return !this.loading && this.error === '' && this.total === 0;
	}

	/** Whether a queue has pages beyond what is loaded. */
	hasMore(queue: QueueName): boolean {
		return this[queue].length < this.totals[queue];
	}

	/** How many a queue holds: the server's count, or what is loaded when that is more. */
	outstanding(queue: QueueName): number {
		return Math.max(this.totals[queue], this[queue].length);
	}

	/**
	 * Append the next page of one queue.
	 *
	 * APPEND, not replace: the operator is working down a list, and swapping
	 * the rows under them would lose their place. Only the asked-for queue
	 * moves — the other two are re-sent by the endpoint and deliberately
	 * ignored, because adopting them would silently reset a page the reader
	 * had already advanced.
	 */
	async more(queue: QueueName) {
		if (this.loadingMore) return;
		this.loadingMore = queue;
		this.moreError[queue] = '';
		try {
			const next = this.page[queue] + 1;
			const q = await api.get<Queue>(`/api/review?${queue}_page=${next}`);
			const rows = q[queue] ?? [];
			if (rows.length > 0) {
				// eslint-disable-next-line @typescript-eslint/no-explicit-any
				(this[queue] as any[]).push(...rows);
				this.page = { ...this.page, [queue]: next };
			}
			if (q.totals) this.totals = q.totals;
			badge.count = this.totals.all;
			this.error = '';
		} catch (err) {
			this.moreError[queue] = messageFor(err, 'Could not load more.');
		} finally {
			this.loadingMore = '';
		}
	}

	async load() {
		this.loading = true;
		try {
			const q = await api.get<Queue>('/api/review');
			this.groupings = q.groupings ?? [];
			this.pairs = q.pairs ?? [];
			this.alerts = q.alerts ?? [];
			this.flags = q.flags ?? [];
			// Falls back to the page's own lengths, so a client against an
			// older server still shows a coherent pair of numbers rather than
			// "50 of 0".
			this.page = q.page ?? { groupings: 0, pairs: 0, alerts: 0, flags: 0 };
			this.totals = q.totals ?? {
				groupings: this.groupings.length,
				pairs: this.pairs.length,
				alerts: this.alerts.length,
				flags: this.flags.length,
				all: this.groupings.length + this.pairs.length + this.alerts.length + this.flags.length
			};
			this.error = '';
			// The TOTAL, not this.total — that is the page's length. Setting it
			// here undid badge.refresh() the moment anyone opened the review
			// page, putting the capped 134 straight back over the real 920.
			badge.count = this.totals.all;
		} catch (err) {
			this.error = messageFor(err, 'Could not load the review queue.');
		} finally {
			this.loading = false;
		}
	}

	async showFiles(groupingID: string) {
		if (this.files[groupingID]) return;
		try {
			const page = await api.get<Page<ReviewFile>>(`/api/review/groupings/${groupingID}/files`);
			// `?? []` is the guard above working for a grouping with no members:
			// storing undefined would leave `files[id]` falsy and refetch on
			// every open, forever.
			this.files[groupingID] = page.items ?? [];
		} catch (err) {
			this.error = messageFor(err, 'Could not load the files behind that decision.');
		}
	}

	// Each answer removes its own row locally rather than reloading the whole
	// queue: a reload would reorder everything under a reader who is working
	// down the list, and the server has already told us the row is settled.
	/**
	 * Answer "is this one book?" — either way.
	 *
	 * `not_one_book` quarantines rather than deleting anything: the files are
	 * mis-FILED, the fix is on disk, and the next scan of a re-filed directory
	 * decides again. What it buys is that the queue stops asking.
	 */
	async resolveGrouping(id: string, answer: string) {
		await this.#answer(
			id,
			async () => {
				await api.post(`/api/review/groupings/${id}`, { answer });
				this.#answered('groupings');
				this.groupings = this.groupings.filter((g) => g.id !== id);
			},
			'Could not record that answer.'
		);
	}

	async resolvePair(id: string, resolution: string, keep: string) {
		await this.#answer(
			id,
			async () => {
				await api.post(`/api/review/pairs/${id}`, { resolution, keep });
				this.#answered('pairs');
				this.pairs = this.pairs.filter((p) => p.id !== id);
			},
			'Could not resolve that pair.'
		);
	}

	/**
	 * Take a person's flag off a book.
	 *
	 * Keyed on the FLAG id for busy and error purposes even though the request
	 * names the edition — that is what the card is, and what the spinner sits
	 * on.
	 */
	async clearFlag(flagID: string, editionID: string, field = '') {
		await this.#answer(
			flagID,
			async () => {
				const q = field ? `?field=${encodeURIComponent(field)}` : '';
				await api.del(`/api/books/${editionID}/flag${q}`);
				this.#answered('flags');
				this.flags = this.flags.filter((f) => f.id !== flagID);
			},
			'Could not clear that flag.'
		);
	}

	/**
	 * Dismiss an alert: a person looked and judged it not worth acting on.
	 *
	 * NO RESOLUTION WORD. The intent is the route and the word is the
	 * server's, so the server's closed vocabulary is not repeated here, and
	 * there is nothing here to get wrong.
	 */
	async dismissAlert(id: string) {
		await this.#answer(
			id,
			async () => {
				await api.post(`/api/review/alerts/${id}/dismiss`);
				this.#answered('alerts');
				this.alerts = this.alerts.filter((a) => a.id !== id);
			},
			'Could not dismiss that alert.'
		);
	}

	/**
	 * Say which part of a book sold in parts a short copy is: the same save as
	 * Edit details' Part, which closes the card as answered on the server.
	 */
	async answerPart(alertID: string, editionID: string, part: { index: number; count: number }) {
		await this.#answer(
			alertID,
			async () => {
				await api.put(`/api/books/${editionID}/details`, { part });
				this.#answered('alerts');
				this.alerts = this.alerts.filter((a) => a.id !== alertID);
			},
			'Could not save that part.'
		);
	}

	/**
	 * A card the server has already closed because what it reported was acted
	 * on (a copy read again from its own files, say). Leaves the page and the
	 * backlog, with no request: there is nothing left to answer.
	 */
	settled(alertID: string) {
		if (!this.alerts.some((a) => a.id === alertID)) return;
		this.#answered('alerts');
		this.alerts = this.alerts.filter((a) => a.id !== alertID);
		badge.count = this.totals.all;
	}

	/**
	 * One fewer waiting, in the BACKLOG and not merely on the page.
	 *
	 * The badge counts the backlog, not what is loaded: setting it from the
	 * page's length would drop it from 920 to 133 on one answer, as if the
	 * queue had emptied itself. The row leaves the page and the backlog
	 * together, which is the only reading that is true of both.
	 */
	#answered(queue: QueueName) {
		this.totals = {
			...this.totals,
			[queue]: Math.max(0, this.totals[queue] - 1),
			all: Math.max(0, this.totals.all - 1)
		};
	}

	async #answer(id: string, run: () => Promise<void>, fallback: string) {
		if (this.busy[id]) return;
		this.busy[id] = true;
		this.error = '';
		try {
			await run();
			badge.count = this.totals.all;
		} catch (err) {
			this.error = messageFor(err, fallback);
		} finally {
			// Cleared in a finally, so a refused answer leaves a row you can
			// try again rather than one wedged mid-request.
			this.busy[id] = false;
		}
	}
}

/**
 * Flattens whatever the engine recorded into label/value rows.
 *
 * DELIBERATELY generic. `signals` and `evidence` are jsonb because the signal
 * set is expected to change, and a renderer that knew their shape would have to
 * change with it — or, worse, silently stop showing a signal it did not
 * recognise. Anything unknown still appears.
 */
export function evidenceRows(obj?: Record<string, unknown>): { label: string; value: string }[] {
	if (!obj) return [];
	const out: { label: string; value: string }[] = [];
	for (const [key, raw] of Object.entries(obj)) {
		out.push({ label: humanise(key), value: render(raw) });
	}
	return out;
}

function render(v: unknown): string {
	if (v === null || v === undefined) return '—';
	if (Array.isArray(v)) return v.map(render).join(', ');
	if (typeof v === 'boolean') return v ? 'yes' : 'no';
	if (typeof v === 'number') {
		// Long floats are noise in a table someone is scanning for a
		// disagreement; two decimals is enough to see one.
		return Number.isInteger(v) ? String(v) : v.toFixed(2);
	}
	if (typeof v === 'object') {
		return Object.entries(v as Record<string, unknown>)
			.map(([k, x]) => `${humanise(k)}: ${render(x)}`)
			.join('; ');
	}
	return String(v);
}

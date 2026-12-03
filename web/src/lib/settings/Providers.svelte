<script lang="ts">
	import NumberStepper from '#lib/NumberStepper.svelte';
	import ProviderKey from './ProviderKey.svelte';
	import FieldNote from '#lib/FieldNote.svelte';
	import GhostRows from '#lib/GhostRows.svelte';
	import EmptyState from '#lib/EmptyState.svelte';
	import StatusChip from '#lib/StatusChip.svelte';
	import Fold from '#lib/Fold.svelte';
	import Notice from '#lib/Notice.svelte';
	import BookRow from '#lib/BookRow.svelte';
	import { bookHref } from '#lib/links.ts';
	import { beat, bookCover, workCover } from '#lib/stagger.ts';
	import { api, messageFor, type Page } from '#lib/api.ts';
	import { FieldErrors } from '#lib/fielderrors.svelte.ts';
	import AutoLoad from '#lib/AutoLoad.svelte';
	import { Resource } from '#lib/resource.svelte.ts';
	import { Paged } from '#lib/paged.svelte.ts';
	import { ago, count, plural, when } from '#lib/format.ts';

	type Provider = {
		code: string;
		label: string;
		enabled: boolean;
		base_url: string;
		requires_api_key: boolean;
		has_api_key: boolean;
		rate_limit_per_min: number;
		timeout_ms: number;
		ttl_days: number;
		negative_ttl_hours: number;
		// How much of a shared daily quota this server leaves unused.
		daily_reserve?: number;
		usage?: Usage;
	};

	// TODAY'S CALLS, by UTC date — the day a provider's quota counts.
	// Hardcover's 5,000 a day belong to the account, across every app, and
	// twice this server spent them all with nothing saying what on.
	type Usage = {
		calls: number;
		refused: number;
		by_kind: { kind: string; calls: number; refused: number }[];
		// What the provider last said is left of its day, and when it resets.
		left?: number;
		resets_at?: string;
		held_until?: string;
		// The provider's host resting after it failed or did not answer,
		// and what it did.
		resting_until?: string;
		resting_why?: string;
	};

	// What each kind of call is for, in plain terms. The server sends
	// its cache endpoint; an unknown one is shown as sent.
	const KINDS: Record<string, string> = {
		'search/book': 'Book searches',
		'search/author-find': 'Author searches',
		'search/series': 'Series searches',
		search: 'Series lookups for your books',
		'search/author': 'Finding authors by name',
		editions: 'Finding authors by ISBN',
		books: "Authors' books and covers",
		book: 'Single books',
		'edition/identifier': 'Editions by ISBN or ASIN',
		'book/defaults': 'Default editions',
		'author/names': 'Pen names',
		'author-image': 'Author portraits',
		trending: 'Trending',
		reader: "Readers' own accounts (sync)"
	};

	function usageLine(p: Provider): string {
		const u = p.usage;
		if (!u) return '';
		// Grouped like the other two numbers on the line; count() does not group.
		const parts = [
			u.calls
				? `Asked ${u.calls.toLocaleString()} ${plural(u.calls, 'time')} today`
				: 'Not asked today'
		];
		if (u.refused) parts.push(`${u.refused} refused`);
		if (u.left !== undefined) parts.push(`${u.left.toLocaleString()} left of the day`);
		if (p.daily_reserve)
			parts.push(`the last ${p.daily_reserve.toLocaleString()} are kept for your account`);
		return parts.join(' · ');
	}

	// Why nothing is being asked, when nothing is: the provider's own refusal,
	// or the reserve reached. '' when it is being asked.
	function pausedLine(p: Provider): string {
		const u = p.usage;
		if (!u) return '';
		if (u.held_until)
			return `Paused until ${when(u.held_until)}: ${p.label} asked to be left alone.`;
		if (u.resting_until)
			return `Resting until ${when(u.resting_until)}: ${p.label} ${u.resting_why ?? 'had trouble'}, so it is given a moment before it is asked again.`;
		if (u.left !== undefined && u.resets_at && u.left <= (p.daily_reserve ?? 0))
			return `Paused until ${when(u.resets_at)}: what is left of today is kept for your account's own use.`;
		return '';
	}

	// A provider nobody asked today, with no quota to speak of, shows nothing.
	function hasUsage(p: Provider): boolean {
		const u = p.usage;
		return !!u && (u.calls > 0 || u.left !== undefined || !!u.held_until || !!u.resting_until);
	}

	// How the lookup that asks these providers is going. Everything here is
	// since the server started: whether each provider answered the last time it
	// was really asked, and what the last run filled. Without it the lookup's
	// only trace is a server log, and "no provider could be reached" — the
	// ordinary state of an instance with no network — looks like a feature that
	// does nothing.
	type Outcome = { at: string; ok: boolean; error?: string };
	type LookupReport = {
		started: string;
		finished: string;
		considered: number;
		filled: number;
		replaced?: number;
		confirmed?: number;
		unanswered: number;
		unreachable: number;
		stopped: boolean;
		error?: string;
	};
	// The bibliography pass that runs before it: the books of each author on the
	// shelf, stored as records to match the shelf against.
	type CatalogueReport = {
		finished: string;
		authors: number;
		matched: number;
		unmatched: number;
		unreachable: number;
		books: number;
		linked: number;
		detached: number;
		// Copies and empty records left out, and the shelf books on a copy:
		// moved to the real book, or kept for a person to look at.
		strays?: number;
		empty?: number;
		joined?: number;
		kept?: number;
		unconfigured: boolean;
		stopped: boolean;
		error?: string;
	};
	// Adoption: the shelf's books matched to their Hardcover records, whose
	// details then replace the folder's under the ranking.
	type AdoptionReport = {
		considered: number;
		adopted: number;
		joined: number;
		held: number;
		fragments: number;
		parts_joined?: number;
		applied: number;
		error?: string;
	};
	// The audio pass: what only Audnexus has, for the recordings on the shelf.
	// Narrator and chapters — nothing else this server talks to holds
	// either, and the file tags say "Track 7" where this says "Zero".
	type AudioReport = {
		finished: string;
		considered: number;
		narrated: number;
		chaptered: number;
		chapters: number;
		unknown: number;
		unreachable: number;
		unconfigured: boolean;
		stopped: boolean;
		error?: string;
	};
	type LookupStatus = {
		running: boolean;
		last: LookupReport | null;
		catalogue?: CatalogueReport | null;
		adoption?: AdoptionReport | null;
		audio?: AudioReport | null;
		providers: Record<string, Outcome>;
	};

	let lookup = $state<LookupStatus | null>(null);
	let lookupError = $state('');
	let starting = $state(false);
	const lookupRunning = $derived(lookup?.running ?? false);

	async function loadLookup() {
		try {
			lookup = await api.get<LookupStatus>('/api/providers/lookup');
			lookupError = '';
		} catch (err) {
			lookupError = messageFor(err, 'Could not load how the lookup is going.');
		}
	}

	async function startLookup() {
		starting = true;
		lookupError = '';
		try {
			lookup = await api.post<LookupStatus>('/api/providers/lookup');
		} catch (err) {
			lookupError = messageFor(err, 'Could not start a lookup.');
		} finally {
			starting = false;
		}
	}

	// Polls only while a run is going. The next tick is armed in a
	// finally, so one failed read cannot leave the page frozen on "running".
	$effect(() => {
		if (!lookupRunning) return;
		let stopped = false;
		let timer: ReturnType<typeof setTimeout>;
		const tick = async () => {
			try {
				await loadLookup();
			} finally {
				if (!stopped) timer = setTimeout(tick, 3000);
			}
		};
		timer = setTimeout(tick, 3000);
		return () => {
			stopped = true;
			clearTimeout(timer);
		};
	});

	function lookupSummary(r: LookupReport): string {
		if (r.stopped) {
			return `Stopped: no provider could be reached for ${count(r.unreachable, 'book')} in a row. The next scan tries again.`;
		}
		const parts = [
			`Looked up ${count(r.considered, 'book')}: ${r.filled} filled, ${r.replaced ?? 0} replaced, ${r.confirmed ?? 0} already right`,
			`${r.unanswered} not known to any provider`
		];
		if (r.unreachable > 0) parts.push(`${r.unreachable} could not be asked`);
		return parts.join(' · ');
	}

	function catalogueSummary(r: CatalogueReport): string {
		if (r.unconfigured)
			return "Authors' books: Hardcover is off or has no key, so none were looked up.";
		if (r.stopped) {
			return `Authors' books stopped: Hardcover could not be reached for ${count(r.unreachable, 'author')} in a row. The next scan tries again.`;
		}
		if (r.authors === 0) return "Authors' books: every author on your shelf is up to date.";
		const parts = [
			`Authors' books: ${r.matched} of ${count(r.authors, 'author')} found, ${count(r.books, 'book')} read, ${r.linked} matched to your shelf`
		];
		if (r.unmatched > 0) parts.push(`${r.unmatched} not confirmed on Hardcover`);
		// A repair the system made on its own has to say so. Silence here would
		// mean a title changing between one week and the next with nothing in
		// the app accounting for it.
		if (r.detached > 0)
			parts.push(
				`${count(r.detached, 'book was', 'books were')} unmatched — the record was not in your language`
			);
		// Hardcover's copies and empty records: said, because a book moving to
		// another record between one week and the next is exactly the change
		// that needs accounting for.
		const skipped = (r.strays ?? 0) + (r.empty ?? 0);
		if (skipped > 0)
			parts.push(`${count(skipped, 'Hardcover record')} left out as copies or empty`);
		if (r.joined)
			parts.push(`${count(r.joined, 'book')} on a copy moved to the real book's record`);
		const kept = r.kept ?? 0;
		if (kept > 0)
			parts.push(`${kept} on a copy left as ${plural(kept, 'it is', 'they are')} for you to check`);
		if (r.unreachable > 0) parts.push(`${r.unreachable} could not be asked`);
		return parts.join(' · ');
	}

	function adoptionSummary(r: AdoptionReport): string {
		const parts = [
			`Your shelf: ${count(r.adopted, 'book')} matched to Hardcover, ${r.applied} updated from their records`
		];
		if (r.joined > 0) parts.push(`${r.joined} joined another copy of the same book`);
		if (r.held > 0) parts.push(`${r.held} left separate for you to check`);
		if (r.parts_joined)
			parts.push(
				`${count(r.parts_joined, 'book')} joined from ${plural(r.parts_joined, 'its', 'their')} parts`
			);
		// A part whose set is not whole waits for the rest to be shelved; only a
		// whole set that could not join is carded.
		if (r.fragments > 0)
			parts.push(`${r.fragments} hold only part of a book, waiting for the rest`);
		if (r.error) parts.push(`stopped: ${r.error}`);
		return parts.join(' · ');
	}

	function audioSummary(r: AudioReport): string {
		if (r.unconfigured)
			return 'Audiobooks: Audnexus is off, so no narrators or chapters were looked up.';
		if (r.stopped) {
			return `Audiobooks stopped: Audnexus could not be reached for ${count(r.unreachable, 'recording')} in a row. The next scan tries again.`;
		}
		if (r.considered === 0)
			return 'Audiobooks: every recording with an ASIN already has its narrator and chapters.';
		const parts = [
			`Audiobooks: ${count(r.narrated, 'narrator')} and ${count(r.chapters, 'chapter')} across ${r.chaptered} of ${count(r.considered, 'recording')}`
		];
		// Not a failure, and worth saying so: Audnexus is Audible's catalogue,
		// and a library holds recordings that were never sold there.
		if (r.unknown > 0) parts.push(`${r.unknown} not in Audible's catalogue`);
		if (r.unreachable > 0) parts.push(`${r.unreachable} could not be asked`);
		if (r.error) parts.push(`stopped: ${r.error}`);
		return parts.join(' · ');
	}

	// WHICH BOOKS the lookup found nothing for.
	//
	// The summary above prints "19 unmatched" and, until this existed, nothing
	// anywhere could name the 19 — not even a sweep of /api/books, because a
	// work inside a collection edition is not listed there and that is one of
	// the reasons a book lands in this list. So the number was the end of the
	// trail rather than the start of one.
	//
	// Collapsed by default because it is a diagnostic, not a daily read, and
	// loaded only when opened so an operator who never asks never pays for it.
	type Unmatched = {
		work_id: string;
		edition_id?: string;
		title: string;
		authors: string[];
		reason: string;
	};
	class UnmatchedList extends Paged<Unmatched> {
		total: number | null = $state(null);

		protected failure = {
			first: 'Could not list those books.',
			more: 'Could not list more of those books.'
		};

		protected url(cursor: string): string {
			const base = '/api/providers/unmatched';
			return cursor ? `${base}?cursor=${encodeURIComponent(cursor)}` : base;
		}

		protected took(page: Page<Unmatched>) {
			if (page.total !== undefined && page.total !== null) this.total = page.total;
		}
	}
	const unmatched = new UnmatchedList();
	let showUnmatched = $state(false);
	let unmatchedAsked = false;

	// The reasons, in plain terms. The server sends a word and the
	// page chooses the sentence, because the same reason reads differently to
	// somebody looking at their own shelf than it would in a log line — and
	// three of these five are about OUR decisions, not their metadata, which
	// the wording has to own rather than imply they filed something wrong.
	const REASONS: Record<string, string> = {
		fragment:
			'Holds only part of the book, so it was refused a record describing the whole — see your review queue',
		collection: 'Sits inside a collection edition, so joining it is your decision',
		no_author: 'Nobody is credited as its author, so there is no bibliography to search',
		author_unknown:
			'Its author holds no book at Hardcover — usually the narrator filed as the author, so no bibliography was ever stored',
		no_title_match: 'Its author is known and their books are stored, so the title is what disagrees'
	};

	// Read the first time it is opened, and not before: a diagnostic nobody
	// opened must not cost a query on every visit to the tab.
	$effect(() => {
		if (showUnmatched && !unmatchedAsked) {
			unmatchedAsked = true;
			void unmatched.load();
		}
	});

	// Which source wins each field, most trusted first. Read-only: the ranking
	// is set by the server and not yet editable
	// here. It lists only the sources that write each field.
	type RankedSource = { kind: string; code?: string; label: string; enabled: boolean };
	type RankedField = { field: string; sources: RankedSource[] };
	const FIELD_LABELS: Record<string, string> = {
		title: 'Title',
		subtitle: 'Subtitle',
		authors: 'Authors',
		narrators: 'Narrators',
		series: 'Series',
		description: 'Description',
		original_publication_date: 'Publication date',
		cover: 'Cover',
		language: 'Language',
		chapters: 'Chapters'
	};
	const ranking = new Resource<RankedField>(
		() => api.get<Page<RankedField>>('/api/providers/ranking'),
		'Could not load which source wins each field.'
	);

	const providers = new Resource<Provider>(
		() => api.get<Page<Provider>>('/api/providers'),
		'Could not load the metadata providers.'
	);

	// Edits are made directly on the loaded rows. Resource.items is $state, so
	// Svelte 5's deep reactivity proxies each object and a bind: writes to it —
	// no separate draft map, and therefore no chance of the two disagreeing.
	//
	// The previous version seeded a draft lazily from inside the template,
	// which mutates state DURING render and Svelte rejects it
	// (state_unsafe_mutation). Reaching for reactivity that already exists is
	// both simpler and the only version that works.
	const fields = new FieldErrors();
	let saving = $state('');
	let error = $state('');

	$effect(() => {
		providers.reload();
		ranking.reload();
		void loadLookup();
	});

	async function save(p: Provider) {
		saving = p.code;
		error = '';
		fields.clear(p.code);
		try {
			await api.patch(`/api/providers/${p.code}`, {
				enabled: p.enabled,
				base_url: p.base_url,
				// Number(): a bound number input still yields a string when the
				// field is cleared and retyped, and the server rejects a string
				// where it wants an int32.
				rate_limit_per_min: Number(p.rate_limit_per_min),
				timeout_ms: Number(p.timeout_ms),
				ttl_days: Number(p.ttl_days),
				negative_ttl_hours: Number(p.negative_ttl_hours),
				// Left out when the server did not send one, so it is kept.
				daily_reserve: p.daily_reserve === undefined ? undefined : Number(p.daily_reserve)
			});
			await providers.reload();
		} catch (err) {
			if (!fields.took(p.code, err)) error = messageFor(err, `Could not save ${p.label}.`);
		} finally {
			saving = '';
		}
	}

	// A CARD OPENS TO ITS SUMMARY: whether it answers and whether its
	// key is in. Its tuning — address, rate, timeout, how long answers are
	// kept — is folded until one of those needs fixing.
</script>

<section class="fs-stack fs-stack--4">
	<h2>Metadata</h2>
	<p class="muted">
		Where book details come from. Every one of these is optional — with none configured the product
		still works, it just knows less. Turning one off narrows what gets filled in; it never breaks
		anything.
	</p>

	{#if error}
		<p class="fs-form-error" role="alert">{error}</p>
	{/if}

	<div class="fs-card lookup">
		<div class="lookup-text">
			<span class="fs-name">Provider lookup</span>
			<span class="muted">
				After every scan, the books of each author on your shelves are fetched from Hardcover, your
				audiobooks are asked about on Audnexus — the only source that knows a recording's narrator
				and its real chapter titles — and then your books' series are looked up. A provider's answer
				replaces one that only came from a folder or a less trusted provider; anything you set or
				locked is never touched, and a chapter list is only ever filled in, never replaced.
			</span>
			{#if lookupError}
				<Notice tone="error" role="alert">{lookupError}</Notice>
			{:else if lookupRunning}
				<Notice role="status"><span class="fs-working">●</span> Looking up books now…</Notice>
			{:else if lookup?.last}
				{#if lookup.catalogue}
					<Notice tone={lookup.catalogue.stopped ? 'error' : 'info'}>
						{catalogueSummary(lookup.catalogue)}
					</Notice>
				{/if}
				{#if lookup.adoption}
					<Notice tone={lookup.adoption.error ? 'error' : 'info'}>
						{adoptionSummary(lookup.adoption)}
					</Notice>
				{/if}
				{#if lookup.audio}
					<Notice tone={lookup.audio.stopped ? 'error' : 'info'}>
						{audioSummary(lookup.audio)}
					</Notice>
				{/if}
				<Notice tone={lookup.last.stopped ? 'error' : 'info'}>
					{lookupSummary(lookup.last)} · {ago(lookup.last.finished)}
				</Notice>
			{:else if lookup}
				<Notice>Not run since the server started.</Notice>
			{/if}
		</div>
		<button class="fs-btn" disabled={starting || lookupRunning} onclick={startLookup}>
			{lookupRunning ? 'Looking up…' : 'Look up now'}
		</button>
	</div>

	<div class="fs-card">
		<span class="fs-name">Books Hardcover has no record for</span>
		<p class="muted ranking-intro">
			Every book on your shelf that holds no record from the provider, and why. Three of the reasons
			are decisions this server made rather than anything wrong with your files.
		</p>
		<Fold
			label={unmatched.total !== null ? `The list · ${unmatched.total}` : 'The list'}
			bind:open={showUnmatched}
		>
			{#if showUnmatched}
				{#if unmatched.loading}
					<GhostRows count={3} label="Loading the books" />
				{:else if unmatched.error}
					<p class="fs-form-error" role="alert">{unmatched.error}</p>
				{:else if unmatched.isEmpty}
					<EmptyState compact
						>Every book on your shelf holds a record. Nothing to explain.</EmptyState
					>
				{:else}
					<ul class="fs-list">
						{#each unmatched.items as b, index (b.work_id)}
							<!-- A book with no edition — one inside a collection — has no page
						     to open, so its title is plain text. -->
							<BookRow
								cover={b.edition_id ? bookCover(b.edition_id) : workCover(b.work_id)}
								title={b.title}
								href={b.edition_id ? bookHref(b.edition_id) : undefined}
								by={b.authors.join(', ') || undefined}
								beat={beat(index)}
							>
								{#snippet facts()}{REASONS[b.reason] ?? b.reason}{/snippet}
							</BookRow>
						{/each}
					</ul>
				{/if}
				<AutoLoad list={unmatched} what="more books" />
			{/if}
		</Fold>
	</div>

	<div class="fs-card">
		<span class="fs-name">Which source wins</span>
		<p class="muted ranking-intro">
			For each detail, the first source that has a value is the one shown, and it replaces what a
			less trusted source said. Anything you edit or lock by hand stays above all of them.
		</p>
		{#if ranking.error}
			<p class="fs-form-error" role="alert">{ranking.error}</p>
		{:else if !ranking.loading}
			<dl class="ranking">
				{#each ranking.items as f (f.field)}
					<dt>{FIELD_LABELS[f.field] ?? f.field}</dt>
					<dd>
						{#each f.sources ?? [] as src, i (src.kind + (src.code ?? ''))}
							{#if i > 0}<span class="muted" aria-hidden="true">{' › '}</span>{/if}
							<span
								class:muted={!src.enabled}
								title={src.enabled ? undefined : 'Not answering: switched off or waiting on a key'}
								>{src.label}</span
							>
						{/each}
					</dd>
				{/each}
			</dl>
		{/if}
	</div>

	{#if providers.loading}
		<GhostRows count={3} label="Loading the providers" />
	{:else if providers.error}
		<p class="fs-form-error" role="alert">{providers.error}</p>
	{:else}
		<ul class="fs-list">
			{#each providers.items as p, index (p.code)}
				<li class="fs-card fs-deal" style="--beat: {beat(index)}">
					<div class="head">
						<label class="fs-check">
							<input type="checkbox" bind:checked={p.enabled} />
							<span class="fs-name">{p.label}</span>
						</label>

						{#if lookup?.providers[p.code]}
							{@const o = lookup.providers[p.code]}
							{#if o.ok}
								<StatusChip tone="ok">Answering · {ago(o.at)}</StatusChip>
							{:else}
								<StatusChip tone="error">Unreachable · {ago(o.at)}</StatusChip>
							{/if}
						{/if}
						{#if p.requires_api_key}
							{#if p.has_api_key}
								<StatusChip tone="ok">Key configured</StatusChip>
							{:else}
								<!-- NOT a warning. Google Books and Hardcover ship
								     needing a key nobody has yet; "add a key to
								     enable this" is an invitation, and rendering it
								     as an error would make a correct fresh install
								     look broken. -->
								<StatusChip>Add a key to enable this</StatusChip>
							{/if}
						{/if}
					</div>

					{#if lookup?.providers[p.code] && !lookup.providers[p.code].ok}
						<!-- The provider's own words, because "unreachable" alone
						     cannot tell a refused key from no network. -->
						<p class="fs-form-error outcome">{lookup.providers[p.code].error}</p>
					{/if}

					{#if hasUsage(p) && p.usage}
						{@const paused = pausedLine(p)}
						<p class="muted usage">{usageLine(p)}</p>
						{#if paused}
							<Notice role="status">{paused}</Notice>
						{/if}
						{#if p.usage.by_kind.length > 0}
							<Fold label="Where today's calls went">
								<dl class="ranking">
									{#each p.usage.by_kind as k (k.kind)}
										<dt>{KINDS[k.kind] ?? k.kind}</dt>
										<dd>
											{k.calls.toLocaleString()}{k.refused ? ` · ${k.refused} refused` : ''}
										</dd>
									{/each}
								</dl>
							</Fold>
						{/if}
					{/if}

					<Fold label="Tuning" open={fields.any(p.code)}>
						<div class="grid">
							<div class="fs-field">
								<label for="{p.code}-url">Base URL</label>
								<input id="{p.code}-url" class="fs-input" bind:value={p.base_url} />
								<FieldNote error={fields.of(p.code, 'base_url')} />
							</div>

							<div class="fs-field">
								<label for="{p.code}-rate">Requests per minute</label>
								<NumberStepper
									id="{p.code}-rate"
									label="requests per minute"
									min="1"
									bind:value={p.rate_limit_per_min}
								/>
								<FieldNote error={fields.of(p.code, 'rate_limit_per_min')} />
							</div>

							<div class="fs-field">
								<label for="{p.code}-timeout">Timeout (ms)</label>
								<NumberStepper
									id="{p.code}-timeout"
									label="timeout"
									min="100"
									step={1000}
									bind:value={p.timeout_ms}
								/>
								<FieldNote error={fields.of(p.code, 'timeout_ms')} />
							</div>

							<div class="fs-field">
								<label for="{p.code}-ttl">Cache results for (days)</label>
								<NumberStepper
									id="{p.code}-ttl"
									label="days to cache"
									min="1"
									bind:value={p.ttl_days}
								/>
								<FieldNote error={fields.of(p.code, 'ttl_days')} />
							</div>

							<div class="fs-field">
								<label for="{p.code}-nttl">Remember “not found” for (hours)</label>
								<NumberStepper
									id="{p.code}-nttl"
									label="hours to remember"
									min="1"
									bind:value={p.negative_ttl_hours}
								/>
								<FieldNote error={fields.of(p.code, 'negative_ttl_hours')}
									>How long before re-asking about a book this provider did not have.</FieldNote
								>
							</div>

							{#if p.daily_reserve !== undefined && (p.daily_reserve > 0 || p.usage?.left !== undefined)}
								<div class="fs-field">
									<label for="{p.code}-reserve">Leave unused each day</label>
									<NumberStepper
										id="{p.code}-reserve"
										label="calls to leave unused"
										min="0"
										step={100}
										bind:value={p.daily_reserve}
									/>
									<FieldNote error={fields.of(p.code, 'daily_reserve')}
										>{p.label}'s daily allowance is your account's, shared with every app you use.
										This server stops asking when only this many are left.</FieldNote
									>
								</div>
							{/if}
						</div>
					</Fold>

					{#if p.requires_api_key}
						<ProviderKey provider={p} changed={() => providers.reload(true)} />
					{/if}

					<div class="fs-actions">
						<button class="fs-btn" disabled={saving === p.code} onclick={() => save(p)}>
							{saving === p.code ? 'Saving…' : 'Save'}
						</button>
					</div>
				</li>
			{/each}
		</ul>
	{/if}
</section>

<style>
	.head {
		display: flex;
		align-items: center;
		gap: var(--fs-space-4);
		flex-wrap: wrap;
		margin-bottom: var(--fs-space-4);
	}
	/* A neutral marker, not a warning colour: "needs a key" is a state, not a
	   problem. */
	.ranking-intro {
		margin: var(--fs-space-2) 0 var(--fs-space-4);
	}
	.ranking {
		display: grid;
		grid-template-columns: max-content 1fr;
		gap: var(--fs-space-2) var(--fs-space-4);
		margin: 0;
	}
	.ranking dt {
		font-weight: var(--fs-weight-medium);
	}
	.ranking dd {
		margin: 0;
	}
	.grid {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(14rem, 1fr));
		gap: var(--fs-space-4);
	}
	.lookup {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: var(--fs-space-4);
		flex-wrap: wrap;
	}
	.lookup-text {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
		flex: 1 1 20rem;
		min-width: 0;
	}
	.outcome {
		font-size: var(--fs-size-body-sm);
		margin: 0;
	}
	.outcome {
		margin-bottom: var(--fs-space-4);
		overflow-wrap: anywhere;
	}
	.usage {
		margin: 0 0 var(--fs-space-2);
		font-size: var(--fs-size-body-sm);
	}
</style>

<script lang="ts">
	import { api, messageFor } from '#lib/api.ts';
	import { count, listOf, plural } from '#lib/format.ts';
	import { PART_FORMAT, partOf, typedPart } from '#lib/part.ts';
	import {
		SEARCH_DEBOUNCE_MS,
		type Book,
		type FieldSource,
		type Rematch
	} from '#lib/catalogue.svelte.ts';
	import Dialog from '#lib/Dialog.svelte';

	// Correcting what the engine got wrong about one book. Every field saved
	// here is locked on the server, so the next scan or provider lookup leaves
	// it alone — the whole reason to correct it rather than wait.
	// trigger: false when a menu opens it (the book page's, by begin()), and
	// this draws only what follows the press.
	let {
		book,
		onsaved,
		trigger = true
	}: { book: Book; onsaved: () => void; trigger?: boolean } = $props();

	// 'naming' is the server's name for the part pair: a scan reads it from
	// the folder name, and the lock stops that.
	type Field = 'title' | 'subtitle' | 'authors' | 'narrators' | 'series' | 'naming';
	type Place = { name: string; position: string };

	let open = $state(false);
	let saving = $state(false);
	let error = $state('');

	// The form's own copy, taken when the dialog opens. People are one per
	// line: a name can hold a comma ("Twain, Mark"), so a comma list
	// would split one person in two.
	let title = $state('');
	let subtitle = $state('');
	let authors = $state('');
	let narrators = $state('');
	let series = $state<Place[]>([]);
	// Which part of a book sold in parts this copy is, as typed. Both blank
	// is a whole book.
	let partIndex = $state('');
	let partCount = $state('');
	let lockChanges = $state<Partial<Record<Field, boolean>>>({});

	// Series autofill. Typing a name offers the series already on the shelf, so
	// picking one files the book beside its siblings instead of founding a
	// second series with a slightly different name — which is exactly what
	// free text did the first time this dialog was used ("Pellucidar" and
	// "At the Earth's Core"). A native <datalist>, like the
	// native <dialog>: the browser already does the keyboard and the popup.
	type SeriesMatch = { id: string; name: string; books: number };
	let suggestions = $state<SeriesMatch[]>([]);
	let searchTimer: ReturnType<typeof setTimeout> | undefined;
	let searchGen = 0;
	const listID = `series-suggestions-${Math.random().toString(36).slice(2)}`;

	function suggest(text: string) {
		clearTimeout(searchTimer);
		const q = text.trim();
		if (!q) {
			suggestions = [];
			return;
		}
		searchTimer = setTimeout(async () => {
			// Only the newest answer lands: a slow reply to "Alc" must not
			// replace the one for "Pellucidar".
			const gen = ++searchGen;
			try {
				const res = await api.get<{ items: SeriesMatch[] }>(
					`/api/series?q=${encodeURIComponent(q)}`
				);
				if (gen === searchGen) suggestions = res.items;
			} catch {
				// Autofill is a convenience; typing a name still works without it.
				if (gen === searchGen) suggestions = [];
			}
		}, SEARCH_DEBOUNCE_MS);
	}
	$effect(() => () => clearTimeout(searchTimer));

	const lines = (s: string) =>
		s
			.split('\n')
			.map((l) => l.trim())
			.filter(Boolean);

	/** Opens the form, filled from the book as it is now. */
	export function begin() {
		start();
	}

	function start() {
		title = book.title;
		subtitle = book.subtitle ?? '';
		authors = (book.authors ?? []).join('\n');
		narrators = (book.narrators ?? []).join('\n');
		series = (book.series ?? []).map((p) => ({ name: p.name ?? '', position: p.position ?? '' }));
		const part = partOf(book.part);
		partIndex = part.count ? String(part.index) : '';
		partCount = part.count ? String(part.count) : '';
		lockChanges = {};
		error = '';
		open = true;
	}

	/** "Hardcover", "From the files" — what a person calls where a value came from. */
	function origin(src: FieldSource | undefined): string {
		switch (src?.source) {
			case 'human':
				return 'Set by hand';
			case 'filetag':
				return 'From the files';
			case 'provider':
				return PROVIDERS[src.source_ref ?? ''] ?? 'From a metadata provider';
			default:
				return 'From the scan';
		}
	}
	const PROVIDERS: Record<string, string> = {
		hardcover: 'Hardcover',
		openlibrary: 'OpenLibrary',
		audnexus: 'Audnexus',
		google_books: 'Google Books'
	};

	// Why a record was found and deliberately NOT taken. These are the
	// adoption pass's own reasons (enrich/adopt.go), worded for the person
	// looking at the book rather than for a log line.
	const HELD: Record<string, string> = {
		fragment:
			'This book holds only part of the whole book, so taking a record for it would label the part as the whole.',
		locked: 'A field you locked would have to be overwritten to join the two.',
		collection: 'The record is for a collection or omnibus, not for this single book.',
		entry: 'The record is one entry inside a collection, not the book itself.'
	};

	// Names the padlocks rather than saying "a field": the locked hold
	// is the one whose whole resolution is a single press, and a message that
	// will not say which field sends a person hunting through five of them.
	function heldBecause(r: Rematch): string {
		const base =
			HELD[r.why ?? ''] ?? 'It needs a person to confirm it, and it is in the review queue.';
		const f = r.locked_fields ?? [];
		if (r.why !== 'locked' || f.length === 0) return base;
		const names = f.map((n: string) => n.replace(/_/g, ' '));
		const list = listOf(names);
		return `The ${list} ${plural(names.length, 'is', 'are')} locked here, and joining the two copies would overwrite ${plural(names.length, 'it', 'them')}. Unlock ${plural(names.length, 'it', 'them')} above and press this again.`;
	}

	const locked = (f: Field) => lockChanges[f] ?? book.sources?.[f]?.locked ?? false;
	const toggleLock = (f: Field) => (lockChanges = { ...lockChanges, [f]: !locked(f) });

	const same = (a: string[], b: string[]) => a.length === b.length && a.every((v, i) => v === b[i]);

	// Taking the match back. The other half of this dialog fixes ONE
	// value and locks it forever; this says the engine matched the wrong book,
	// which is a different answer and usually the true one — the title, the
	// series and the blurb are all wrong together because they all came from
	// the same record. Nothing is lost by pressing it: no value is overwritten,
	// and the next lookup is free to match again, so the ordinary outcome is
	// that the book repairs itself without anyone typing a title.
	let detaching = $state(false);
	// Held open after a detach rather than closed, because the two halves of
	// this are one action in a person's head: the match was wrong, so take it
	// back and find the right one. Closing the dialog made them reopen it to
	// reach the button below.
	let detached = $state(false);
	async function detach() {
		detaching = true;
		error = '';
		rematch = null;
		try {
			await api.del(`/api/books/${book.id}/match`);
			detached = true;
			onsaved();
		} catch (err) {
			error = messageFor(err, 'Could not take that match back.');
		} finally {
			detaching = false;
		}
	}

	// Asking for a new match. No provider call happens: every record
	// the provider gave us is already stored, so this restates the title from
	// the folder the files are in and re-runs the same matching the scheduled
	// pass runs. That is why it answers immediately and why it is worth
	// pressing even with no network.
	let rematching = $state(false);
	let rematch: Rematch | null = $state(null);
	async function lookUpAgain() {
		rematching = true;
		error = '';
		try {
			rematch = await api.post<Rematch>(`/api/books/${book.id}/match`);
			onsaved();
		} catch (err) {
			error = messageFor(err, 'Could not look that book up again.');
		} finally {
			rematching = false;
		}
	}

	// What the outcome means, in the person's terms. `held` is the one worth
	// spelling out: a record WAS found and deliberately not taken, which is a
	// different thing from finding nothing and reads as a bug if unexplained.
	function rematchMessage(r: Rematch): string {
		const restored = r.title_restored ? ` The title is back to “${r.title}”.` : '';
		switch (r.outcome) {
			case 'matched':
				return `Matched.${restored} The record's values are on the book now.`;
			case 'joined':
				return `Joined to the book that already holds that record.${restored}`;
			case 'held':
				return (
					`Found a record but did not take it${restored ? ':' : '.'}${restored} ` + heldBecause(r)
				);
			case 'already_matched':
				return 'This book is already matched.';
			default:
				return (
					`Nothing in the catalogue matches this book yet.${restored} ` +
					(r.authors_due > 0
						? 'Its author will be read again on the next lookup.'
						: 'Add an author to the book so a lookup has something to search for.')
				);
		}
	}

	async function save(e: SubmitEvent) {
		e.preventDefault();
		// Only what changed. An untouched field sent back as-is would be
		// recorded as set by hand and locked, which is a claim nobody made.
		const body: Record<string, unknown> = {};
		if (title.trim() !== book.title) body.title = title;
		if (subtitle.trim() !== (book.subtitle ?? '')) body.subtitle = subtitle;
		if (!same(lines(authors), book.authors ?? [])) body.authors = lines(authors);
		if (!same(lines(narrators), book.narrators ?? [])) body.narrators = lines(narrators);
		const places = series
			.map((p) => ({ name: p.name.trim(), position: p.position.trim() }))
			.filter((p) => p.name);
		const before = (book.series ?? []).map((p) => `${p.name ?? ''}#${p.position ?? ''}`);
		if (
			!same(
				places.map((p) => `${p.name}#${p.position}`),
				before
			)
		)
			body.series = places;

		// Blank is 0, which the server reads as a whole book.
		const part = typedPart(partIndex, partCount);
		if (!part) {
			error = PART_FORMAT;
			return;
		}
		const was = partOf(book.part);
		if (part.index !== was.index || part.count !== was.count) body.part = part;

		// A field being saved is locked by the save itself, so only the
		// fields left untouched carry a separate lock or unlock.
		const confirm: Field[] = [];
		const unlock: Field[] = [];
		for (const [f, want] of Object.entries(lockChanges) as [Field, boolean][]) {
			if (f in body || want === (book.sources?.[f]?.locked ?? false)) continue;
			(want ? confirm : unlock).push(f);
		}
		if (confirm.length) body.confirm = confirm;
		if (unlock.length) body.unlock = unlock;

		if (Object.keys(body).length === 0) {
			open = false;
			return;
		}
		saving = true;
		error = '';
		try {
			await api.put(`/api/books/${book.id}/details`, body);
			open = false;
			onsaved();
		} catch (err) {
			error = messageFor(err, 'Could not save those changes.');
		} finally {
			saving = false;
		}
	}
</script>

{#snippet provenance(f: Field, name: string, hint = '')}
	<span class="origin">
		{hint ? `${hint} · ` : ''}{origin(book.sources?.[f])}
		<button
			type="button"
			class="lock"
			aria-label="Lock {name.toLowerCase()}"
			aria-pressed={locked(f)}
			onclick={() => toggleLock(f)}
		>
			{locked(f) ? 'Locked' : 'Lock'}
		</button>
	</span>
{/snippet}

{#if trigger}
	<button type="button" class="fs-btn fs-btn--ghost" onclick={start}>Edit details</button>
{/if}

<Dialog bind:open title="Edit details">
	<form class="fs-stack fs-stack--4 edit" onsubmit={save}>
		<p class="muted">
			Anything you change is locked, so a scan or a metadata lookup will not change it back.
		</p>
		{#if error}
			<p class="fs-form-error" role="alert">{error}</p>
		{/if}

		<div class="fs-field">
			<label for="ed-title">Title</label>
			<input id="ed-title" class="fs-input" bind:value={title} required />
			{@render provenance('title', 'Title')}
		</div>
		<div class="fs-field">
			<label for="ed-subtitle">Subtitle</label>
			<input id="ed-subtitle" class="fs-input" bind:value={subtitle} />
			{@render provenance('subtitle', 'Subtitle')}
		</div>
		<div class="fs-field">
			<label for="ed-authors">Authors</label>
			<textarea id="ed-authors" class="fs-input" rows="2" bind:value={authors}></textarea>
			{@render provenance('authors', 'Authors', 'One per line')}
		</div>
		{#if book.format === 'audiobook'}
			<div class="fs-field">
				<label for="ed-narrators">Narrators</label>
				<textarea id="ed-narrators" class="fs-input" rows="2" bind:value={narrators}></textarea>
				{@render provenance('narrators', 'Narrators', 'One per line')}
			</div>
		{/if}

		<fieldset class="fs-field">
			<legend>Series</legend>
			{#each series as place, i (i)}
				<div class="place">
					<input
						class="fs-input"
						aria-label="Series name"
						list={listID}
						autocomplete="off"
						bind:value={place.name}
						oninput={(e) => suggest(e.currentTarget.value)}
						placeholder="Series"
					/>
					<input
						class="fs-input pos"
						aria-label="Position in series"
						bind:value={place.position}
						placeholder="#"
					/>
					<button
						type="button"
						class="fs-btn fs-btn--ghost fs-btn--compact"
						aria-label="Remove from {place.name || 'this series'}"
						onclick={() => (series = series.filter((_, j) => j !== i))}>✕</button
					>
				</div>
			{/each}
			<datalist id={listID}>
				{#each suggestions as s (s.id)}
					<option value={s.name}>{count(s.books, 'book')}</option>
				{/each}
			</datalist>
			<button
				type="button"
				class="fs-btn fs-btn--ghost fs-btn--compact add"
				onclick={() => (series = [...series, { name: '', position: '' }])}>Add a series</button
			>
			{@render provenance('series', 'Series')}
		</fieldset>

		<!-- A copy that is one part of a book sold in parts: it is never taken
		     for the whole book, and its parts are joined once they are all
		     here. -->
		<fieldset class="fs-field">
			<legend>Part</legend>
			<div class="place">
				<input
					class="fs-input pos"
					aria-label="Part number"
					inputmode="numeric"
					bind:value={partIndex}
					placeholder="#"
				/>
				<span>of</span>
				<input
					class="fs-input pos"
					aria-label="Number of parts"
					inputmode="numeric"
					bind:value={partCount}
					placeholder="#"
				/>
			</div>
			{@render provenance('naming', 'Part', 'Blank for a whole book')}
		</fieldset>

		{#if book.matched_to && !detached}
			<div class="match">
				<p>
					Matched to {PROVIDERS[book.matched_to] ?? 'a metadata provider'}. If the wrong book was
					matched, take it back. Nothing is deleted: the values stay as they are, anything you have
					locked is kept, and you can look the book up again straight afterwards.
				</p>
				<button
					type="button"
					class="fs-btn fs-btn--ghost fs-btn--compact"
					disabled={detaching}
					onclick={detach}>{detaching ? 'Taking it back…' : 'Take the match back'}</button
				>
			</div>
		{:else}
			<div class="match">
				<p>
					Not matched to a metadata provider. Looking it up again restates the title from the folder
					the files are in and searches the records already stored — no provider is contacted, so it
					answers straight away.
				</p>
				{#if rematch}
					<p class="outcome">{rematchMessage(rematch)}</p>
				{/if}
				<button
					type="button"
					class="fs-btn fs-btn--ghost fs-btn--compact"
					disabled={rematching}
					onclick={lookUpAgain}>{rematching ? 'Looking it up…' : 'Look it up again'}</button
				>
			</div>
		{/if}

		<div class="actions">
			<button type="button" class="fs-btn fs-btn--ghost" onclick={() => (open = false)}
				>Cancel</button
			>
			<button type="submit" class="fs-btn" disabled={saving}>{saving ? 'Saving…' : 'Save'}</button>
		</div>
	</form>
</Dialog>

<style>
	.edit .muted {
		margin: 0;
	}
	fieldset {
		border: 0;
		padding: 0;
		margin: 0;
	}
	legend {
		padding: 0;
		margin-bottom: var(--fs-space-2);
	}
	.origin {
		font-size: var(--fs-size-tiny);
		color: var(--fs-text-secondary);
	}
	.lock {
		margin-left: var(--fs-space-2);
		padding: 0 var(--fs-space-2);
		border: var(--fs-border);
		border-radius: var(--fs-radius-pill);
		background: none;
		font: inherit;
		color: var(--fs-text-secondary);
		cursor: pointer;
	}
	.lock[aria-pressed='true'] {
		border-color: var(--fs-accent);
		color: var(--fs-text-primary);
	}
	.place {
		display: flex;
		gap: var(--fs-space-2);
		align-items: center;
	}
	.place .fs-input {
		flex: 1;
		min-width: 0;
	}
	.place .pos {
		flex: 0 0 5rem;
	}
	.add {
		align-self: flex-start;
	}
	.actions {
		display: flex;
		justify-content: flex-end;
		gap: var(--fs-space-3);
	}
	.match {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: var(--fs-space-2);
		padding-top: var(--fs-space-3);
		border-top: var(--fs-border);
	}
	.match p {
		margin: 0;
		font-size: var(--fs-size-tiny);
		color: var(--fs-text-secondary);
	}
	/* The answer, as opposed to the explanation above it: primary text so the
	   thing that just happened is not the quietest line in the dialog. */
	.match p.outcome {
		color: var(--fs-text-primary);
	}
</style>

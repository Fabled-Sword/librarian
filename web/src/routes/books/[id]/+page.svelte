<script lang="ts">
	import GhostRows from '#lib/GhostRows.svelte';
	import Fold from '#lib/Fold.svelte';
	import CoverArt from '#lib/CoverArt.svelte';
	import { page } from '$app/state';

	import { api, messageFor } from '#lib/api.ts';
	import { authorHref, bookHref, narratorHref, readHref, seriesHref } from '#lib/links.ts';
	import { copyLabel, type Book, type ReadingState } from '#lib/catalogue.svelte.ts';
	import { confidence, runtime } from '#lib/format.ts';
	import CoverPicker from '#lib/CoverPicker.svelte';
	import DeleteEdition from '#lib/DeleteEdition.svelte';
	import EditDetails from '#lib/EditDetails.svelte';
	import FlagBook from '#lib/FlagBook.svelte';
	import FileList from '#lib/FileList.svelte';
	import HardcoverLink from '#lib/HardcoverLink.svelte';
	import ReadAgain from '#lib/ReadAgain.svelte';
	import Menu, { type MenuItem } from '#lib/Menu.svelte';
	import HardcoverSend from '#lib/HardcoverSend.svelte';
	import StarRating from '#lib/StarRating.svelte';
	import SeriesStrip from '#lib/SeriesStrip.svelte';
	import BookNotes from '#lib/reader/BookNotes.svelte';
	import { player } from '#lib/player.svelte.ts';
	import { session } from '#lib/session.svelte.ts';

	let book = $state<Book | null>(null);
	let loading = $state(true);
	let error = $state('');
	// What the server said after this edition was deleted: the page
	// then has no book to show, only that.
	let deleted = $state('');
	// What reading the copy again from its own files did.
	let reread = $state('');

	// The forms the Edit and Something wrong menus open (bound below the bar).
	let editForm = $state<ReturnType<typeof EditDetails>>();
	let flagForm = $state<ReturnType<typeof FlagBook>>();
	let rereadForm = $state<ReturnType<typeof ReadAgain>>();
	let deleteForm = $state<ReturnType<typeof DeleteEdition>>();

	/** Changing the book: its details, the copy itself. */
	const editItems = $derived.by((): MenuItem[] => {
		if (!book) return [];
		const out: MenuItem[] = [];
		if (book.can_edit) {
			out.push({ label: 'Edit details', onselect: () => editForm?.begin() });
		}
		if (session.mayDeleteEditions)
			out.push({ label: 'Delete this edition', onselect: () => deleteForm?.begin() });
		return out;
	});

	/** When the book is not what it should be: its details, which book it is, the copy. */
	const wrongItems = $derived.by((): MenuItem[] => {
		if (!book) return [];
		const out: MenuItem[] = [];
		if (book.can_edit) {
			// Already marked, the mark itself shows below the bar with its way back.
			if (!(book.flags ?? []).some((f) => !f.field_name))
				out.push({ label: 'The details are wrong', onselect: () => flagForm?.begin() });
			out.push({ label: 'This is a different book', onselect: () => rereadForm?.begin() });
		}
		return out;
	});

	// Derived, not read once on mount: a series strip links one book to the
	// next, and SvelteKit keeps this component for a link within the route, so
	// an id read once left the page on the first book while the URL moved on.
	// A $derived string only changes when the id does, so an unrelated
	// URL change does not refetch.
	const id = $derived(page.params.id);

	/** After a correction: the server's word on what the book now says. */
	async function reload() {
		try {
			book = await api.get<Book>(`/api/books/${id}`);
		} catch (err) {
			error = messageFor(err, 'Could not load that book.');
		}
	}

	$effect(() => {
		const want = id;
		let cancelled = false;
		book = null;
		error = '';
		deleted = '';
		reread = '';
		loading = true;
		(async () => {
			try {
				const b = await api.get<Book>(`/api/books/${want}`);
				if (!cancelled) book = b;
			} catch (err) {
				if (!cancelled) error = messageFor(err, 'Could not load that book.');
			} finally {
				if (!cancelled) loading = false;
			}
		})();
		return () => {
			cancelled = true;
		};
	});

	const isAudio = $derived(book?.format === 'audiobook');

	// The tags real libraries contain: "en", "eng", "en-GB", "ja".
	// Intl.DisplayNames turns them into the reader's own language and returns
	// the tag unchanged for one it does not know, which is the right fallback —
	// showing "ja" is honest, showing nothing loses a fact.
	const language = $derived.by(() => {
		if (!book?.language) return '';
		try {
			return (
				new Intl.DisplayNames(undefined, { type: 'language' }).of(book.language) ?? book.language
			);
		} catch {
			return book.language;
		}
	});

	// Named for a reader rather than by scheme code. Ordered most useful first,
	// which is not the order a map iterates in.
	const ID_LABELS: Record<string, string> = {
		isbn13: 'ISBN',
		isbn10: 'ISBN-10',
		asin: 'ASIN'
	};
	const identifiers = $derived.by(() => {
		const ids = book?.identifiers ?? {};
		return Object.keys(ID_LABELS)
			.filter((k) => ids[k])
			.map((k) => [ID_LABELS[k], ids[k]] as [string, string]);
	});

	let marking = $state(false);
	let markError = $state('');

	/**
	 * "Read on 6 September 2026" — or how many times, when it is more than one.
	 *
	 * finished_records is a history, so a re-read is a second row. Saying only
	 * "Read" would throw away the one thing the history is for.
	 */
	const readLine = $derived.by(() => {
		if (!book?.finished) return '';
		const when = book.finished_at
			? new Date(book.finished_at).toLocaleDateString(undefined, {
					year: 'numeric',
					month: 'long',
					day: 'numeric'
				})
			: '';
		const times = book.times_finished ?? 1;
		if (times > 1) {
			return when ? `Read ${times} times, most recently on ${when}.` : `Read ${times} times.`;
		}
		return when ? `Read on ${when}.` : 'Read.';
	});

	/**
	 * The server's answer is what the page believes, never a locally flipped
	 * boolean: unmarking a book finished twice leaves it FINISHED, and a client
	 * that guessed would clear the tick on a book the reader has read. Both
	 * endpoints return the state they left behind, so this is one round trip
	 * and no refetch.
	 */
	async function toggleFinished() {
		if (!book) return;
		const url = `/api/books/${book.id}/finished`;
		marking = true;
		markError = '';
		try {
			const res = book.finished
				? await api.del<ReadingState>(url)
				: await api.post<ReadingState>(url);
			book = {
				...book,
				finished: res.finished,
				finished_at: res.finished_at,
				times_finished: res.times_finished,
				// Finishing a book is not giving up on it; the server cleared it.
				did_not_finish: res.finished ? false : book.did_not_finish
			};
		} catch (err) {
			markError = messageFor(err, 'Could not save that.');
		} finally {
			marking = false;
		}
	}
	/**
	 * Did not finish: the reader giving up on a book, and taking it
	 * back. Finishing a book clears it on the server, so the page takes the
	 * flag from the answer rather than flipping its own.
	 */
	async function toggleDNF() {
		if (!book) return;
		const url = `/api/books/${book.id}/dnf`;
		marking = true;
		markError = '';
		try {
			const res = book.did_not_finish
				? await api.del<{ did_not_finish: boolean }>(url)
				: await api.post<{ did_not_finish: boolean }>(url);
			book = { ...book, did_not_finish: res.did_not_finish };
		} catch (err) {
			markError = messageFor(err, 'Could not save that.');
		} finally {
			marking = false;
		}
	}
	// Rounded to whole percents. The engine stores four decimal places and none
	// of them help anyone decide whether to trust a grouping.
	const sureness = $derived(confidence(book?.confidence));
</script>

<svelte:head>
	<title>{book ? `${book.title} · Fabled Librarian` : 'Fabled Librarian'}</title>
</svelte:head>

<p class="back"><a class="fs-back" href="/library">← Library</a></p>

{#if deleted}
	<p role="status">{deleted}</p>
{:else if loading}
	<GhostRows count={1} cover label="Loading the book" />
{:else if error}
	<p class="fs-form-error" role="alert">{error}</p>
{:else if book}
	<!-- Keyed so the pickers, forms and file list below start fresh for the
	     next book rather than carrying the last one's open state across. -->
	{#key book.id}
		<article class="detail">
			<!-- Whole over a blur of itself, or a spine: the one way a cover is
			     drawn (CoverArt). The title is the page's heading, so the
			     art says nothing a reader would miss. -->
			<div class="art fs-cover-frame">
				<CoverArt src={book.cover_url} title={book.title} />
			</div>

			<div class="facts">
				<h1>{book.title}</h1>

				{#if book.subtitle}
					<p class="sub">{book.subtitle}</p>
				{/if}
				{#if book.author_links?.length}
					<!-- Each name opens its author's page. -->
					<p class="by">
						{#each book.author_links as a, i (a.id)}{i > 0 ? ', ' : ''}<a href={authorHref(a.id)}
								>{a.name}</a
							>{/each}
					</p>
				{:else if book.authors?.length}
					<p class="by">{book.authors.join(', ')}</p>
				{/if}
				{#if book.narrators?.length}
					<!-- Named separately from the author, never folded into one
				     byline: which performance you are holding is the thing an
				     audiobook listener actually chooses between. -->
					<p class="muted">
						Read by
						{#if book.narrator_links?.length}
							{#each book.narrator_links as n, i (n.id)}{i > 0 ? ', ' : ''}<a
									href={narratorHref(n.id)}>{n.name}</a
								>{/each}
						{:else}
							{book.narrators.join(', ')}
						{/if}
					</p>
				{/if}
				{#if book.copies?.length}
					<!-- The reader's other copies. The shelves draw one card per
				     book in each library, so the dramatized production, the other
				     format and the omnibus it is printed in are reached from here. -->
					<p class="copies muted">
						Also here:
						{#each book.copies as c, i (c.id)}{i > 0 ? ' · ' : ''}<a href={bookHref(c.id)}
								>{copyLabel(c)}</a
							>{/each}
					</p>
				{/if}

				<!-- THE READER'S CONTROLS FIRST. They were under the specs,
				     the blurb, the identifiers, the Hardcover match, the cover picker
				     and the file list, a scroll away on every book with a long
				     description; the buttons that change the book's state belong near
				     the top. -->
				<div class="do">
					{#if isAudio}
						{@const here = player.book?.id === book.id}
						<!-- `book` captured as a const, because the handler is a CLOSURE
					     over `$state` and so reads it whenever it is clicked, not
					     now. `{:else if book}` narrows the template; it cannot
					     narrow a function that runs later, when `book` may be null
					     again — which is exactly what `player.open` must never be
					     handed. Found by turning the typecheck on. -->
						{@const playing = book}
						<button class="fs-btn" onclick={() => (here ? player.toggle() : player.open(playing))}>
							{here && player.playing ? 'Pause' : here ? 'Resume' : 'Play'}
						</button>
					{:else}
						<!-- The ebook reader, opened where they left off. A full
						     load, not a client route: the reader's page is the one
						     served under an enforced script policy (web/embed.go),
						     and only a fresh document gets the header. -->
						<a class="fs-btn" href={readHref(book.id)} data-sveltekit-reload>Read</a>
					{/if}

					<!-- Offered for both, and deliberately: whether you have read a
				     book is a fact about you, whatever you read it in. -->
					<button
						class="fs-btn"
						class:fs-btn--ghost={book.finished}
						disabled={marking}
						onclick={toggleFinished}
					>
						{marking ? 'Saving…' : book.finished ? 'Mark unread' : 'Mark read'}
					</button>
					{#if !book.finished}
						<button class="fs-btn fs-btn--ghost" disabled={marking} onclick={toggleDNF}>
							{book.did_not_finish ? 'Back to reading' : 'Did not finish'}
						</button>
					{/if}

					<!-- Looking after the book, under two names rather than six
					     buttons: Edit for changing it,
					     Something wrong for when it is not what it should be. Each
					     entry only for someone the server would let do it — a
					     button that can only fail is worse than none. -->
					{#if editItems.length}
						<Menu label="Edit" items={editItems} />
					{/if}
					{#if wrongItems.length}
						<Menu label="Something wrong" items={wrongItems} />
					{/if}
				</div>

				<!-- What a menu entry opens, below the bar: a form, a question
				     asked twice, or what the book is marked as. -->
				{#if book.can_edit}
					<EditDetails bind:this={editForm} trigger={false} {book} onsaved={reload} />
					<!-- The other half of correcting a book: EditDetails wants the
					     right answer, this one does not need one. -->
					<FlagBook bind:this={flagForm} trigger={false} {book} onchanged={reload} />
					<!-- A copy catalogued as another book: off that
					     record and read again from its own files. -->
					<ReadAgain
						bind:this={rereadForm}
						trigger={false}
						{book}
						onreread={(said) => {
							reread = said;
							void reload();
						}}
					/>
				{/if}
				{#if session.mayDeleteEditions}
					<DeleteEdition
						bind:this={deleteForm}
						trigger={false}
						{book}
						ondeleted={(said) => (deleted = said)}
					/>
				{/if}

				{#if book.finished}
					<p class="read muted">
						{readLine}
					</p>
				{/if}
				{#if book.did_not_finish && !book.finished}
					<p class="read muted">You didn't finish this one.</p>
				{/if}
				{#if book.my_rating}
					<!-- Yours, on the book rather than this copy, and sent to
					     your Hardcover when you send your reading there. -->
					<StarRating bookID={book.id} mine={book.my_rating} />
				{/if}
				{#if markError}
					<p class="fs-form-error" role="alert">{markError}</p>
				{/if}
				{#if reread}
					<p class="read muted" role="status">{reread}</p>
				{/if}

				<!-- READING ORDER: the controls, then what the book is about
				     and where it sits in its series, then the facts of this copy,
				     then its plumbing folded. -->
				{#if book.description}
					<!-- The largest single thing this page was missing. Most
				     sidecars carry one and ingest was reading
				     past it, so a book page had a format, a runtime and nothing
				     to read. -->
					<div class="blurb">
						{#each book.description.split(/\n{2,}/) as para (para)}
							<p>{para}</p>
						{/each}
					</div>
				{/if}

				{#if book.genres?.length || book.tags?.length}
					<!-- Labels, not filters. These come from four vocabularies that
				     disagree — "Science Fiction & Fantasy" and "Science Fiction
				     And Fantasy" both turn up in one library — so a facet built on
				     them would be four filters for one idea. When a provider
				     supplies BISAC codes, THOSE become the browsable thing. -->
					<ul class="subjects">
						{#each book.tags ?? [] as t (t)}
							<li class="tag">{t}</li>
						{/each}
						{#each book.genres ?? [] as g (g)}
							<li>{g}</li>
						{/each}
					</ul>
				{/if}

				<!-- After what the book is about: the series is context for the book
			     you are on, not the reason you opened the page. One strip per
			     series, because an omnibus sits in its own and in each of its
			     components'. -->
				{#each book.series ?? [] as p (p.id)}
					<SeriesStrip place={p} currentID={book.id} format={book.format} />
				{/each}

				{#if !isAudio}
					<!-- Highlights and notes made in the reader, the reader's own and
					     those shared with the book's readers. -->
					<BookNotes bookID={book.id} />
				{/if}

				<dl class="specs">
					<div>
						<dt>Format</dt>
						<dd>{isAudio ? 'Audiobook' : 'Ebook'}{book.abridged ? ' · Abridged' : ''}</dd>
					</div>
					{#if book.edition}
						<!-- Beside the format, because it is the same kind of fact: what
					     this printing IS. Three editions of one book share a title,
					     and without this the page cannot say which one you opened. -->
						<div>
							<dt>Edition</dt>
							<dd>{book.edition}</dd>
						</div>
					{/if}
					{#if book.part}
						<div>
							<dt>Part</dt>
							<!-- One release across several folders — not a series
						     position, and deliberately not shown as one. -->
							<dd>{book.part}</dd>
						</div>
					{/if}
					{#if isAudio && book.runtime_seconds}
						<div>
							<dt>Runtime</dt>
							<dd>{runtime(book.runtime_seconds)}</dd>
						</div>
					{/if}
					{#if !isAudio && book.page_count}
						<div>
							<dt>Length</dt>
							<dd>{book.page_count} pages</dd>
						</div>
					{/if}
					{#if book.published_year}
						<div>
							<dt>Published</dt>
							<!-- The YEAR. The sidecars state nothing finer, and a day
						     rendered here would be one nobody wrote down. -->
							<dd>{book.published_year}</dd>
						</div>
					{/if}
					{#if book.publisher}
						<div>
							<dt>Publisher</dt>
							<dd>{book.publisher}</dd>
						</div>
					{/if}
					{#if language}
						<div>
							<dt>Language</dt>
							<dd>{language}</dd>
						</div>
					{/if}
					{#if book.series?.length}
						<div>
							<dt>Series</dt>
							<dd>
								{#each book.series as p, i (p.id)}
									{i > 0 ? ' · ' : ''}<a href={seriesHref(p.id)}>{p.name}</a>{p.position
										? ` · Book ${p.position}`
										: ''}
								{/each}
							</dd>
						</div>
					{/if}
					{#if book.status && book.status !== 'confirmed'}
						<div>
							<dt>Grouping</dt>
							<dd class="unsure">
								Needs review{sureness ? ` · ${sureness}` : ''}
							</dd>
						</div>
					{/if}
				</dl>

				{#if identifiers.length > 0}
					<dl class="ids">
						{#each identifiers as [label, value] (label)}
							<dt>{label}</dt>
							<dd>{value}</dd>
						{/each}
					</dl>
				{/if}

				<!-- The book's plumbing, folded: the Hardcover match, the
				     cover choice and the files the grouping holds. Each is worth
				     reaching and none is why a reader opened the page. -->
				<div class="manage">
					<Fold label="Hardcover, cover and files">
						<!-- What a reader's status and progress will be sent to Hardcover
				     against, or why nothing can be. -->
						<HardcoverLink
							bookID={book.id}
							title={book.title}
							link={book.hardcover}
							canEdit={book.can_edit}
							onchange={reload}
						/>
						{#if book.hardcover_sync}
							<HardcoverSend bookID={book.id} sync={book.hardcover_sync} />
						{/if}

						<CoverPicker
							bookID={book.id}
							title={book.title}
							onpick={(url) => {
								// Reassigned through the object so the <img> above changes on
								// the same tick the thumbnail's ring does. A book whose big
								// cover lags its own picker by a page reload looks broken.
								if (book) book = { ...book, cover_url: url };
							}}
						/>

						<!-- What the grouping actually holds. The page states a verdict —
				     "Needs review", a confidence — and until now gave the reader no
				     way to check it against anything. -->
						<FileList bookID={book.id} format={book.format} />
					</Fold>
				</div>
			</div>
		</article>
	{/key}
{/if}

<style>
	.sub {
		margin: 0 0 var(--fs-space-2);
		font-size: var(--fs-size-body);
		color: var(--fs-text-secondary);
	}
	/* Measured rather than full-width: a blurb set across a wide page is the
	   one block here nobody finishes reading. */
	.blurb {
		max-width: var(--fs-layout-prose);
		margin-top: var(--fs-space-4);
		line-height: var(--fs-leading-body);
	}
	.blurb p {
		margin: 0 0 var(--fs-space-3);
	}
	.blurb p:last-child {
		margin-bottom: 0;
	}
	.subjects {
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-2);
		margin: var(--fs-space-4) 0 0;
		padding: 0;
		list-style: none;
	}
	.subjects li {
		padding: 2px var(--fs-space-2);
		border: var(--fs-border);
		border-radius: var(--fs-radius-pill);
		font-size: var(--fs-size-tiny);
		color: var(--fs-text-secondary);
	}
	/* Audible's own taxonomy, and the cleaner half. Marked so the difference
	   is visible rather than asserted only in a comment. */
	.subjects .tag {
		border-color: var(--fs-accent);
		color: var(--fs-text-primary);
	}
	.ids {
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-1) var(--fs-space-3);
		margin: var(--fs-space-4) 0 0;
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
	}
	.ids dt {
		font-weight: var(--fs-weight-medium);
	}
	.ids dd {
		margin: 0 var(--fs-space-3) 0 0;
		font-variant-numeric: tabular-nums;
	}
	.copies {
		margin: var(--fs-space-1) 0 0;
	}
	.read {
		margin: var(--fs-space-2) 0 0;
	}
	.back {
		margin: 0 0 var(--fs-space-4);
	}
	.detail {
		display: grid;
		gap: var(--fs-space-6);
		/* One column on a phone, cover-beside-facts from tablet up. The cover
		   column is fixed rather than fractional so the art is the same size
		   here as it would be anywhere else. */
		grid-template-columns: 1fr;
		align-items: start;
	}
	@media (min-width: 40rem) {
		.detail {
			grid-template-columns: 14rem 1fr;
		}
	}
	.art {
		max-width: 14rem;
	}
	.facts {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-3);
		min-width: 0;
	}
	.by {
		margin: 0;
		font-size: var(--fs-size-body);
	}
	.specs {
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-5);
		margin: var(--fs-space-3) 0 0;
	}
	.specs dt {
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-tertiary, var(--fs-text-secondary));
	}
	.specs dd {
		margin: var(--fs-space-1) 0 0;
		font-size: var(--fs-size-body-sm);
	}
	.unsure {
		color: var(--fs-accent);
	}
	.do {
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-3);
		margin-top: var(--fs-space-4);
	}
	.by a {
		color: inherit;
		text-decoration: none;
	}
	.by a:hover {
		text-decoration: underline;
	}
	.manage {
		margin-top: var(--fs-space-6);
		padding-top: var(--fs-space-4);
		border-top: var(--fs-border);
	}
</style>

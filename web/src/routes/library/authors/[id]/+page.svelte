<script lang="ts">
	import EmptyState from '#lib/EmptyState.svelte';
	import { count } from '#lib/format.ts';
	import PersonHeader from '#lib/PersonHeader.svelte';
	import SeriesBlocks from '#lib/SeriesBlocks.svelte';
	// One author, and their books on the shelf: SECTIONS by format, SERIES
	// within them. Two levels, and neither hides anything — see `sectionsOf`
	// for why a book sits in each format it is held in, and why a third
	// "format not known" section is required.
	import { page } from '$app/state';
	import GhostTiles from '#lib/GhostTiles.svelte';
	import MergeAuthor from '#lib/MergeAuthor.svelte';
	import { session } from '#lib/session.svelte.ts';
	import {
		AuthorView,
		blocksOf,
		inSection,
		sectionsOf,
		type BookBlock,
		type BookSection,
		type CatalogueBook
	} from '#lib/authors.svelte.ts';

	const view = new AuthorView();

	// The id comes from the URL, so this page is deep-linkable — which is the
	// whole reason it is a route rather than a panel. Re-loads when the id
	// changes, so one author's page → another's works without a remount.
	let id = $derived(page.params.id ?? '');
	$effect(() => {
		if (id) void view.load(id);
	});

	const SECTIONS: { key: BookSection; label: string }[] = [
		{ key: 'audio', label: 'Audiobooks' },
		{ key: 'ebook', label: 'Books' },
		{ key: 'unknown', label: 'Format not known' }
	];

	// Sectioned by format, then BLOCKED by series inside each — two passes,
	// once per load, rather than filtering the list six times in the template.
	//
	// BLOCKS, not change-detected headings: a heading printed when the series
	// name changes can open a group and never close one, so a standalone that
	// followed a series would render as though it belonged to it. Grouping
	// first makes that unrepresentable — a book is inside exactly one
	// container, and the container is drawn around it.
	const grouped = $derived.by(() => {
		const bySection: Record<BookSection, CatalogueBook[]> = { audio: [], ebook: [], unknown: [] };
		for (const b of view.books) {
			for (const s of sectionsOf(b)) bySection[s].push(inSection(b, s));
		}
		const out: Record<BookSection, BookBlock[]> = {
			audio: blocksOf(bySection.audio),
			ebook: blocksOf(bySection.ebook),
			unknown: blocksOf(bySection.unknown)
		};
		return { bySection, out };
	});

	const marking = (path: string) => view.marking[path] === true;

	function tally(): string {
		const a = view.author;
		if (!a) return '';
		return a.books > 0 ? `${count(a.books, 'book')} on the shelf` : 'No books on your shelf';
	}
</script>

<svelte:head>
	<title>{view.author ? `${view.author.name} · Authors` : 'Authors'} · Fabled Librarian</title>
</svelte:head>

<p class="back"><a class="fs-back" href="/library/authors">← All authors</a></p>

{#if view.missing}
	<!-- An id that names nobody is NOT an author with no books, and saying "no
	     books" for it would send the reader looking for books that were never
	     the problem. -->
	<EmptyState title="No such author">
		This author is not in your library.
		{#snippet action()}
			<a class="fs-btn" href="/library/authors">Back to the authors</a>
		{/snippet}
	</EmptyState>
{:else if view.error}
	<p class="fs-form-error" role="alert">{view.error}</p>
{:else if view.loading}
	<GhostTiles count={8} min="8rem" label="Loading the author" />
{:else if view.author}
	{@const a = view.author}
	<PersonHeader name={a.name} portrait={a.portrait} tally={tally()} />

	{#if view.writeError}
		<p class="fs-form-error" role="alert">{view.writeError}</p>
	{/if}

	<!-- ABOVE THE BOOKS on purpose, and only for an admin. The reason to reach
	     for this control is that the list below is INCOMPLETE — half of this
	     author's books are on somebody else's page — so it belongs where that
	     suspicion arises rather than after a scroll past everything the page
	     did find. -->
	{#if session.mayMergePeople}
		<MergeAuthor
			keepID={a.id}
			keepName={a.name}
			aliases={a.aliases ?? []}
			joined={a.joined ?? []}
			unrecorded={view.unrecorded}
			busy={marking(`/api/authors/${a.id}/merge`) ||
				marking(`/api/authors/${a.id}/name`) ||
				Object.keys(view.marking).some((u) => u.includes('/joined/'))}
			onMerge={(retireID, name) => view.merge(a.id, retireID, name)}
			onRename={(name) => view.rename(a.id, name)}
			onUndoJoin={(joinID) => view.undoJoin(a.id, joinID)}
		/>
	{/if}

	{#if view.books.length === 0}
		<p class="muted">None of this author's books are on a shelf you can open.</p>
	{:else}
		{#each SECTIONS as section (section.key)}
			{@const blocks = grouped.out[section.key]}
			{#if blocks.length > 0}
				<!-- A SECTION IS A PANEL, not a heading with things loose beneath it:
				     a container is what makes a group readable as one, and what stops
				     the run of books inside it leaking into the next heading. -->
				<section class="fs-card sec">
					<header class="sec-head">
						<h2>{section.label}</h2>
						<span class="muted n">{grouped.bySection[section.key].length}</span>
					</header>

					<SeriesBlocks {blocks} level={3} />
				</section>
			{/if}
		{/each}
	{/if}
{/if}

<style>
	.back {
		margin: 0 0 var(--fs-space-4);
	}

	/* A PANEL, so a section reads as one thing: a border and a ground are what
	   say where a group starts and — the half a heading could never do — where
	   it ends. */
	.sec {
		padding: var(--fs-space-5);
		margin-bottom: var(--fs-space-5);
	}
	.sec-head {
		display: flex;
		align-items: baseline;
		gap: var(--fs-space-2);
		margin-bottom: var(--fs-space-4);
	}
	h2 {
		font-size: var(--fs-size-h3);
	}
	.n {
		font-family: var(--fs-font-body);
		font-size: var(--fs-size-body-sm);
		font-variant-numeric: tabular-nums;
	}
</style>

<script lang="ts">
	// Library → Books: every book on the shelf in one library, a card each,
	// narrowed by where you stand with it and sorted one of five ways. The
	// choice is the address, so Back from a book lands on the same view.
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import AutoLoad from '#lib/AutoLoad.svelte';
	import BookCard from '#lib/BookCard.svelte';
	import EmptyState from '#lib/EmptyState.svelte';
	import FilterChips from '#lib/FilterChips.svelte';
	import GhostTiles from '#lib/GhostTiles.svelte';
	import NoLibraries from '#lib/NoLibraries.svelte';
	import PageHeader from '#lib/PageHeader.svelte';
	import SortSelect from '#lib/SortSelect.svelte';
	import { count } from '#lib/format.ts';
	import { ShelfLibraries } from '#lib/shelflibraries.svelte.ts';
	import {
		READING_STATES,
		SHELF_SORTS,
		ShelfBooks,
		shelfQueryFrom,
		shelfQueryString,
		type ShelfQuery
	} from '#lib/shelfbooks.svelte.ts';
	import { beat } from '#lib/stagger.ts';

	const shelf = new ShelfBooks();
	const libraries = new ShelfLibraries();
	void libraries.load();

	const asked = $derived(shelfQueryFrom(page.url?.searchParams ?? new URLSearchParams()));

	// One library at a time, as on Home.
	const libraryID = $derived(libraries.pick(asked.library));
	const query = $derived<ShelfQuery>({ ...asked, library: libraryID });

	$effect(() => {
		if (!libraries.loaded) return;
		shelf.query = query;
		void shelf.load();
	});

	function choose(change: Partial<ShelfQuery>) {
		libraries.choose(change.library ?? '');
		const next = { ...query, ...change };
		// Replaced, not pushed: each chip pressed is not a page to go Back
		// through. The view is still the address, so Back from a book returns.
		void goto(`/library/books${shelfQueryString(next)}`, { replace: true, reset: false });
	}

	const filtered = $derived(query.state !== '');
</script>

<svelte:head>
	<title>Books · Library · Fabled Librarian</title>
</svelte:head>

<PageHeader
	title="Books"
	inNavbar
	count={shelf.total !== null && !shelf.loading ? count(shelf.total, 'book') : undefined}
>
	{#snippet actions()}
		<SortSelect value={query.sort} sorts={SHELF_SORTS} onchange={(sort) => choose({ sort })} />
	{/snippet}
</PageHeader>

{#if libraries.error}
	<p class="fs-form-error" role="alert">{libraries.error}</p>
{/if}

{#if libraries.list.length > 1}
	<FilterChips
		label="Choose a library"
		choices={libraries.list.map((l) => ({ id: l.id, label: l.name }))}
		chosen={libraryID}
		onchoose={(library) => choose({ library })}
	/>
{/if}

<FilterChips
	label="Where you are with them"
	choices={READING_STATES}
	chosen={query.state}
	onchoose={(state) => choose({ state: state as ShelfQuery['state'] })}
/>

{#if shelf.error}
	<p class="fs-form-error" role="alert">{shelf.error}</p>
{:else if !libraries.loaded || shelf.loading}
	<GhostTiles count={12} label="Loading the books" />
{:else if shelf.isEmpty}
	{#if filtered}
		<EmptyState title="None here">No book in this library is in that state for you.</EmptyState>
	{:else if libraries.list.length === 0}
		<NoLibraries />
	{:else}
		<EmptyState title="No books yet">This library has not been scanned.</EmptyState>
	{/if}
{:else}
	<ul class="fs-tiles">
		{#each shelf.items as b, index (b.id)}
			<li class="fs-deal" style="--beat: {beat(index)}"><BookCard book={b} /></li>
		{/each}
	</ul>

	<AutoLoad list={shelf} what="more books" />
{/if}

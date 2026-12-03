<script lang="ts">
	// Library → Series: every series with a book in one library, a card each,
	// narrowed by where you stand with it and sorted by name or by newest
	// arrival. The choice is the address, so Back from a series returns here.
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import AutoLoad from '#lib/AutoLoad.svelte';
	import EmptyState from '#lib/EmptyState.svelte';
	import FilterChips from '#lib/FilterChips.svelte';
	import GhostTiles from '#lib/GhostTiles.svelte';
	import NoLibraries from '#lib/NoLibraries.svelte';
	import PageHeader from '#lib/PageHeader.svelte';
	import SortSelect from '#lib/SortSelect.svelte';
	import SeriesCard from '#lib/SeriesCard.svelte';
	import { ShelfLibraries } from '#lib/shelflibraries.svelte.ts';
	import {
		SERIES_SORTS,
		SERIES_STATES,
		SeriesShelf,
		seriesQueryFrom,
		seriesQueryString,
		type SeriesQuery
	} from '#lib/seriesshelf.svelte.ts';
	import { beat } from '#lib/stagger.ts';

	const shelf = new SeriesShelf();
	const libraries = new ShelfLibraries();
	void libraries.load();

	const asked = $derived(seriesQueryFrom(page.url?.searchParams ?? new URLSearchParams()));
	const libraryID = $derived(libraries.pick(asked.library));
	const query = $derived<SeriesQuery>({ ...asked, library: libraryID });

	$effect(() => {
		if (!libraries.loaded) return;
		shelf.libraryID = query.library;
		shelf.state = query.state;
		shelf.sort = query.sort;
		void shelf.load();
	});

	function choose(change: Partial<SeriesQuery>) {
		libraries.choose(change.library ?? '');
		// Replaced, not pushed: each chip pressed is not a page to go Back
		// through.
		const next = { ...query, ...change };
		void goto(`/library/series${seriesQueryString(next)}`, { replace: true, reset: false });
	}
</script>

<svelte:head>
	<title>Series · Library · Fabled Librarian</title>
</svelte:head>

<PageHeader title="Series" inNavbar>
	{#snippet actions()}
		<SortSelect value={query.sort} sorts={SERIES_SORTS} onchange={(sort) => choose({ sort })} />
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
	choices={SERIES_STATES}
	chosen={query.state}
	onchoose={(state) => choose({ state: state as SeriesQuery['state'] })}
/>

{#if shelf.error}
	<p class="fs-form-error" role="alert">{shelf.error}</p>
{:else if !libraries.loaded || shelf.loading}
	<GhostTiles count={6} min="18rem" label="Loading the series" />
{:else if shelf.isEmpty}
	{#if query.state}
		<EmptyState title="None here">No series in this library is in that state for you.</EmptyState>
	{:else if libraries.list.length === 0}
		<NoLibraries />
	{:else}
		<EmptyState title="No series yet">
			A series shows here once two of its books are known and one is in this library.
		</EmptyState>
	{/if}
{:else}
	<ul class="grid">
		{#each shelf.cards as c, index (c.id)}
			<li class="fs-deal" style="--beat: {beat(index)}"><SeriesCard series={c} /></li>
		{/each}
	</ul>

	<AutoLoad list={shelf} what="more series" />
{/if}

<style>
	.grid {
		list-style: none;
		margin: var(--fs-space-4) 0 0;
		padding: 0;
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(18rem, 1fr));
		gap: var(--fs-space-4);
	}
</style>

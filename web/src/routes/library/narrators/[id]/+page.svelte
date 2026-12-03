<script lang="ts">
	// One narrator, and the books they read that you can open: in series,
	// each series in reading order, then the books in no series.
	import { page } from '$app/state';
	import EmptyState from '#lib/EmptyState.svelte';
	import GhostTiles from '#lib/GhostTiles.svelte';
	import { blocksOf } from '#lib/authors.svelte.ts';
	import { count } from '#lib/format.ts';
	import PersonHeader from '#lib/PersonHeader.svelte';
	import SeriesBlocks from '#lib/SeriesBlocks.svelte';
	import { NarratorView } from '#lib/narrators.svelte.ts';

	const view = new NarratorView();
	const id = $derived(page.params?.id ?? '');
	$effect(() => {
		if (id) void view.load(id);
	});

	const blocks = $derived(blocksOf(view.books));
</script>

<svelte:head>
	<title
		>{view.narrator ? `${view.narrator.name} · Narrators` : 'Narrators'} · Fabled Librarian</title
	>
</svelte:head>

<p class="back"><a class="fs-back" href="/library/narrators">← All narrators</a></p>

{#if view.missing}
	<EmptyState title="No such narrator">
		This narrator is not in your library.
		{#snippet action()}
			<a class="fs-btn" href="/library/narrators">Back to the narrators</a>
		{/snippet}
	</EmptyState>
{:else if view.error}
	<p class="fs-form-error" role="alert">{view.error}</p>
{:else if view.loading}
	<GhostTiles count={8} min="8rem" label="Loading the narrator" />
{:else if view.narrator}
	{@const n = view.narrator}
	<PersonHeader
		name={n.name}
		portrait={n.portrait}
		tally={n.books > 0 ? `Read ${count(n.books, 'book')} on your shelf` : 'No books on your shelf'}
	/>

	{#if view.books.length === 0}
		<p class="muted">None of the books this narrator read is on a shelf you can open.</p>
	{:else}
		<SeriesBlocks {blocks} level={2} />
	{/if}
{/if}

<style>
	.back {
		margin: 0 0 var(--fs-space-4);
	}
</style>

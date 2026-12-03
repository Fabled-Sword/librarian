<script lang="ts">
	// The Series shelf: a strip of series cards, newest arrival
	// first, that continues itself as it is scrolled sideways.
	//
	// It draws nothing when it holds nothing — an empty shelf is not a
	// section — and nothing when it could not load, as Continuing and New
	// arrivals do: the library below is right there and still works.
	import AutoLoad from './AutoLoad.svelte';
	import ShelfRow from './ShelfRow.svelte';
	import SeriesCard from './SeriesCard.svelte';
	import { SeriesShelf } from './seriesshelf.svelte';
	import { beat } from './stagger';

	let { libraryID }: { libraryID: string } = $props();

	const shelf = new SeriesShelf();
	let scroller: HTMLElement | undefined = $state();

	// Reloads when the library on screen changes, so choosing audiobooks
	// also chooses which series are shown.
	$effect(() => {
		shelf.libraryID = libraryID;
		void shelf.load();
	});
</script>

{#if shelf.cards.length > 0}
	<ShelfRow title="Series" columns="content" bind:scroller>
		{#each shelf.cards as c, index (c.id)}
			<li class="fs-deal" style="--beat: {beat(index)}"><SeriesCard series={c} /></li>
		{/each}
		{#if shelf.hasMore || shelf.loadingMore || shelf.moreError}
			<li class="more">
				<AutoLoad list={shelf} what="more series" within={scroller} />
			</li>
		{/if}
	</ShelfRow>
{/if}

<style>
	/* The continuation sits in the row as a narrow column, so the sentinel
	   is the thing at the right edge that scrolling brings into view. */
	.more {
		display: flex;
		align-items: center;
	}
</style>

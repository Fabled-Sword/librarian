<script lang="ts">
	// Up next: one card per series the reader is reading through, the
	// book after the furthest they have reached. A book on the shelf is its
	// ordinary card; one that is not here is the catalogue's card, greyed and
	// banded.
	//
	// Draws nothing when empty or when it could not load, as every shelf above
	// the library does.
	import BookCard from './BookCard.svelte';
	import ShelfRow from './ShelfRow.svelte';
	import CatalogueBookCard from './CatalogueBookCard.svelte';
	import { player } from './player.svelte';
	import { beat } from './stagger';
	import { UpNext, asCatalogueBook } from './upnext.svelte';

	let { libraryID }: { libraryID: string } = $props();

	const shelf = new UpNext();

	// Reloads when the library changes, and when the player picks up a book —
	// starting the next one is what moves a series along.
	$effect(() => {
		void player.book?.id;
		void shelf.load(libraryID);
	});
</script>

{#if shelf.items.length > 0}
	<ShelfRow title="Up next">
		{#each shelf.items as it, index (it.series.id)}
			<li class="fs-stack fs-stack--1 fs-deal" style="--beat: {beat(index)}">
				<!-- Which series this is the next of, above the card: the card
					     itself names the book, not why it is here. -->
				<span class="series" title={it.series.name}>
					{it.series.name}{#if it.position}&nbsp;· {it.position}{/if}
				</span>
				{#if it.book}
					<BookCard book={it.book} />
				{:else}
					<CatalogueBookCard book={asCatalogueBook(it)} />
				{/if}
			</li>
		{/each}
	</ShelfRow>
{/if}

<style>
	.series {
		font-size: var(--fs-size-tiny);
		letter-spacing: var(--fs-tracking-tiny);
		text-transform: uppercase;
		color: var(--fs-text-tertiary);
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
</style>

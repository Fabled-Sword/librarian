<script lang="ts">
	import BookCard from './BookCard.svelte';
	import ShelfRow from './ShelfRow.svelte';
	import { beat } from './stagger';
	import { api, type Page } from './api';
	import type { Book } from './catalogue.svelte';
	import { player } from './player.svelte';

	interface Props {
		title: string;
		endpoint: string;
		/**
		 * 'row' scrolls sideways — a shelf above the library. 'grid' wraps —
		 * the one shelf at the foot of the page, which has the width to itself
		 * (Suggestions).
		 */
		layout?: 'row' | 'grid';
	}

	let { title, endpoint, layout = 'row' }: Props = $props();

	let books = $state<Book[]>([]);

	// A shelf that could not load draws NOTHING — no error, no empty frame.
	// It is a supplementary row above the library, and a red message where a
	// "keep going" strip should be is worse than the strip being absent: the
	// library itself is right there and still works.
	//
	// Reads player.book on purpose. That is what subscribes this effect to the
	// player picking up a different book, so a title you just started appears
	// on the shelf without a reload — which is the moment the shelf is most
	// obviously wrong if it does not.
	$effect(() => {
		void player.book?.id;
		const url = endpoint;

		let cancelled = false;
		(async () => {
			try {
				const res = await api.get<Page<Book>>(url);
				if (!cancelled) books = res.items;
			} catch {
				if (!cancelled) books = [];
			}
		})();
		return () => {
			cancelled = true;
		};
	});
</script>

{#if books.length > 0}
	<ShelfRow {title} {layout}>
		{#each books as b, index (b.id)}
			<li class="fs-deal" style="--beat: {beat(index)}"><BookCard book={b} /></li>
		{/each}
	</ShelfRow>
{/if}

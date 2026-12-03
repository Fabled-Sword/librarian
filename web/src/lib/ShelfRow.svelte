<script lang="ts">
	import type { Snippet } from 'svelte';

	/**
	 * A titled shelf on the library page: its heading and a row
	 * of cards that scrolls sideways — or wraps, for the one shelf at the foot
	 * of the page. Shelf, Up next and Series each drew this row themselves,
	 * two of them with a comment saying it was "the same row Shelf draws".
	 *
	 * A ROW that scrolls sideways by default, not a grid that wraps. A shelf
	 * above the library which reflows into three rows on a narrow screen pushes
	 * everything below it off the page. The one at the foot of the page asks
	 * for 'grid': nothing is below it to push.
	 *
	 * The children are the shelf's <li>s; what is in them is the caller's.
	 */
	let {
		title,
		layout = 'row',
		columns = 'tile',
		scroller = $bindable(),
		head,
		children
	}: {
		title: string;
		layout?: 'row' | 'grid';
		/** 'tile' is a book card's width; 'content' sizes each column to its card. */
		columns?: 'tile' | 'content';
		/** The scrolling list, for an AutoLoad continuing inside it. */
		scroller?: HTMLElement;
		/** Anything said under the heading, above the row: a failed write. */
		head?: Snippet;
		children: Snippet;
	} = $props();
</script>

<section>
	<h2 class="fs-subhead">{title}</h2>
	{@render head?.()}
	<ul bind:this={scroller} class:grid={layout === 'grid'} class:fit={columns === 'content'}>
		{@render children()}
	</ul>
</section>

<style>
	section {
		margin-bottom: var(--fs-space-6);
	}
	ul {
		list-style: none;
		margin: 0;
		padding: 0 0 var(--fs-space-2);
		display: grid;
		grid-auto-flow: column;
		grid-auto-columns: var(--fs-layout-tile);
		gap: var(--fs-space-4);
		overflow-x: auto;
		/* Each card snaps to the left edge, so a flick lands on a book rather
		   than halfway between two. */
		scroll-snap-type: x proximity;
	}
	ul > :global(li) {
		scroll-snap-align: start;
		min-width: 0;
	}
	/* A card as wide as what it holds — a series card is as wide as its
	   stack of covers. */
	ul.fit {
		grid-auto-columns: max-content;
		align-items: start;
	}
	/* auto-fill, not auto-fit: with auto-fit a single book stretches to the
	   full width, which reads as a broken layout rather than as one book. */
	ul.grid {
		grid-auto-flow: row;
		grid-template-columns: repeat(auto-fill, minmax(var(--fs-layout-tile), 1fr));
		gap: var(--fs-space-5) var(--fs-space-4);
		overflow-x: visible;
		scroll-snap-type: none;
	}
</style>

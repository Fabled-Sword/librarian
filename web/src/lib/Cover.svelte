<script lang="ts">
	// A book's cover at row size, for every place a list names a book without
	// being a shelf of them — the review queue, the log.
	//
	// The URL is one of this instance's two cover routes, never a provider's:
	// /api/works/{id}/cover (the shelf's own picture first, then the one the
	// book's Hardcover record names) or /api/books/{id}/cover (the edition's
	// own, then its work's). Both answer 404 for "no cover", so the placeholder is decided
	// by the image failing rather than by a flag every list would have to
	// carry — and a card never shows a broken image.
	//
	// The look is BookCard's: the same picture twice, the lower blurred to
	// fill and the upper contained, so a square audiobook cover sits in its own
	// colours inside the 2:3 frame; and a spine rather than a grey box when
	// there is nothing to show. The spine carries no title: every row that
	// draws a Cover names the book beside it, and a title drawn twice is read
	// twice by anything reading the page.
	//
	// `size` is row (the default, beside a line of text) or panel (a book on
	// its own, at the size of a panel).
	import CoverArt from './CoverArt.svelte';

	let {
		src,
		size = 'row',
		dim = false
	}: {
		src: string;
		size?: 'row' | 'panel';
		/** Greyed: a book not on the shelf yet (CoverArt). */
		dim?: boolean;
	} = $props();
</script>

<span class="cover fs-cover-frame" class:panel={size === 'panel'} aria-hidden="true">
	<CoverArt {src} {dim} />
</span>

<style>
	.cover {
		flex: none;
		width: var(--fs-layout-thumb);
	}
	.cover.panel {
		width: 8rem;
		border-radius: var(--fs-radius-md);
	}
</style>

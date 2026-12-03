<script lang="ts">
	/**
	 * A cover inside whatever frame holds it: the row's Cover, a
	 * shelf's BookCard, the catalogue's card, a Series card's stack, the book
	 * page's series strip. It fills its frame, which must be positioned and
	 * clip its overflow; the frame decides the size and the shape.
	 *
	 * THE SAME IMAGE TWICE. The lower copy is cropped to fill and blurred, so
	 * the letterbox around a square audiobook cover is the cover's own colours
	 * rather than a grey hole; the upper is contained, so nothing is ever
	 * cropped off a jacket: the full art, never a crop. Two <img> of one URL,
	 * not a canvas: the browser decodes it once and paints it twice, and it is
	 * right on the first frame.
	 *
	 * A SPINE, NOT A GREY BOX, when there is no picture — "we looked and there
	 * is none" is a different fact from "still loading", and a shelf of grey
	 * rectangles is unreadable. The spine can carry the title; it is hidden
	 * from a screen reader, because every card names its book beside it.
	 *
	 * Both cover routes answer 404 for "no cover", so a failed load falls back
	 * to the spine rather than a broken image.
	 */
	let {
		src,
		title = '',
		dim = false
	}: {
		src: string | null | undefined;
		/** Drawn on the spine when there is no picture. */
		title?: string;
		/** Greyed: a book the catalogue knows and the shelf does not hold. */
		dim?: boolean;
	} = $props();

	let failed = $state(false);
	// A new book in the same frame (a list re-sorted, a row reused) gets its
	// own chance to load.
	$effect(() => {
		void src;
		failed = false;
	});
</script>

{#if src && !failed}
	<img class="fill" class:dim {src} alt="" aria-hidden="true" loading="lazy" />
	<img class="art" class:dim {src} alt="" loading="lazy" onerror={() => (failed = true)} />
{:else}
	<span class="spine" class:dim aria-hidden="true">
		{#if title}<span class="fs-clamp">{title}</span>{/if}
	</span>
{/if}

<style>
	.fill,
	.art,
	.spine {
		position: absolute;
		inset: 0;
		width: 100%;
		height: 100%;
	}
	.fill {
		object-fit: cover;
		filter: blur(1rem) saturate(1.3) brightness(0.8);
		/* Scaled up because a blur samples past the element's edges and would
		   otherwise show a translucent rim where there is nothing to sample. */
		transform: scale(1.15);
	}
	.art {
		display: block;
		object-fit: contain;
	}
	/* The suggestion of a spine down the binding edge, so a coverless book
	   still reads as a book rather than as a failure to load. */
	.spine {
		box-sizing: border-box;
		display: flex;
		align-items: flex-end;
		padding: var(--fs-space-2);
		border-left: 3px solid var(--fs-accent);
		background: linear-gradient(160deg, var(--fs-surface-hover), var(--fs-surface-raised));
	}
	.spine span {
		font-family: var(--fs-font-display);
		font-size: var(--fs-size-body-sm);
		line-height: var(--fs-leading-heading);
		color: var(--fs-text-secondary);
		--lines: 4;
	}
	.dim {
		filter: grayscale(1) brightness(0.55);
	}
	.fill.dim {
		filter: grayscale(1) brightness(0.4) blur(1rem);
	}
</style>

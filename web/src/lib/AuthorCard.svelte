<script lang="ts">
	// An author as a tile, in the grid's own shape.
	//
	// It MATCHES BookCard's geometry deliberately — the same aspect box, the same well, the same
	// focus ring — because an author card and a book card sit in grids the
	// reader moves between, and two tile shapes would read as two products.
	//
	// It does not SHARE BookCard's markup, and that is a judgment rather than
	// laziness: a book card carries a play button, a runtime and a finished
	// state, none of which an author has, and the shared part is a dozen lines
	// of CSS. A wrapper taking eight props to serve both would be harder to
	// read than two files that look alike.
	//
	// NO COUNTS on the card: a card is a face and a name, and the author's own
	// page carries the count.
	import { initials } from '#lib/format.ts';
	import type { CatalogueAuthor } from '#lib/authors.svelte.ts';
	import { authorHref } from '#lib/links.ts';

	// href is where the card opens: the author's page, unless the card is
	// drawing the person as something else (a narrator).
	let { author, href }: { author: CatalogueAuthor; href?: string } = $props();
	const to = $derived(href ?? authorHref(author.id));

	// The face when there is no portrait (initials() in format.ts).
	const face = $derived(initials(author.name));
</script>

<article class="card">
	<div class="frame">
		<a class="well" href={to}>
			{#if author.portrait}
				<!-- alt is empty and the name is below: a screen reader
				     announcing the portrait would say the name twice. -->
				<img class="art" src={author.portrait} alt="" loading="lazy" />
			{:else}
				<span class="initials" aria-hidden="true">{face}</span>
			{/if}
		</a>
	</div>
	<a class="block" href={to}>
		<span class="name fs-clamp">{author.name}</span>
	</a>
</article>

<style>
	.card {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
		min-width: 0;
	}
	.frame {
		position: relative;
	}
	/* Square rather than a book's portrait ratio: a face reads better in a
	   square, and it keeps an author tile distinguishable from a book tile at
	   a glance even though the two grids match otherwise. */
	.well {
		display: flex;
		align-items: center;
		justify-content: center;
		aspect-ratio: 1;
		overflow: hidden;
		border-radius: var(--fs-radius-md);
		border: var(--fs-border);
		background: var(--fs-surface-raised);
		text-decoration: none;
	}
	.well:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
	.art {
		width: 100%;
		height: 100%;
		object-fit: cover;
	}
	.initials {
		font-family: var(--fs-font-display);
		font-size: var(--fs-size-h2);
		font-weight: var(--fs-weight-medium);
		color: var(--fs-text-tertiary);
		letter-spacing: var(--fs-tracking-tiny);
	}
	.block {
		display: flex;
		flex-direction: column;
		gap: 0.1rem;
		min-width: 0;
		text-decoration: none;
		color: inherit;
	}
	.block:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
		border-radius: var(--fs-radius-sm);
	}
	.name {
		font-size: var(--fs-size-body-sm);
		font-weight: var(--fs-weight-medium);
		/* Two lines then ellipsis (fs-clamp): "Jules Verne" fits, "Mary Elizabeth
		   Braddon" wraps, and neither should push the row below out of line. */
	}
</style>

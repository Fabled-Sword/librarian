<script lang="ts">
	// One series on the Series shelf: its name, how many of its books
	// are here, the first few of them overlapped in series order, and one
	// button that starts the reader where they are in it.
	//
	// THE COVERS WHOLE. Each cover sits in its format's box — square for an
	// audiobook, 2:3 for an ebook — contained, with a blurred copy of itself
	// filling whatever it does not, the way Audiobookshelf draws a jacket
	// whose shape does not match the shelf. Nothing is cropped and a stray
	// shape does not break the row.
	//
	// ONE LINK AND ONE BUTTON: no per-book links here; away from the play
	// button the whole card opens the series view, and the play button is
	// transparent, without words, a circle in the middle. So the
	// card is a single link to the series, and the button sits over the middle
	// of it — beside the link, not inside it, because a button inside an
	// anchor is invalid markup.
	import { player } from './player.svelte';
	import Tick from '#lib/Tick.svelte';
	import CoverArt from './CoverArt.svelte';
	import { bookHref, seriesHref } from '#lib/links.ts';
	import { booksLabel, nextBeyond, nextVerb, undrawn, type SeriesCard } from './seriesshelf.svelte';
	import type { Book } from './catalogue.svelte';

	let { series }: { series: SeriesCard } = $props();

	const next = $derived(series.next);
	const beyond = $derived(nextBeyond(series));
	const rest = $derived(undrawn(series));
	const verb = $derived(nextVerb(series));
	// An ebook has no reader yet, so its circle opens the book's page rather
	// than promising reading it cannot keep.
	const playable = $derived(next?.format === 'audiobook');
	const isThisOne = $derived(!!next && player.book?.id === next.id);
	const playing = $derived(isThisOne && player.playing);
</script>

<article class="card">
	<a
		class="face"
		href={seriesHref(series.id)}
		aria-label="{series.name}, {booksLabel(series.books)}"
	>
		{@render body()}
	</a>

	{#if next}
		<!-- Words for a screen reader only: the circle says it to the eye. -->
		{#if playable}
			<button
				class="go"
				onclick={() => (isThisOne ? player.toggle() : player.open(next))}
				aria-label={playing ? `Pause ${next.title}` : `${verb} ${next.title}`}
			>
				{#if playing}
					<svg viewBox="0 0 16 16" aria-hidden="true">
						<rect x="4" y="3" width="3" height="10" />
						<rect x="9" y="3" width="3" height="10" />
					</svg>
				{:else}
					<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M5.5 3l8 5-8 5z" /></svg>
				{/if}
			</button>
		{:else}
			<a class="go" href={bookHref(next.id)} aria-label="{verb} {next.title}">
				<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M5.5 3l8 5-8 5z" /></svg>
			</a>
		{/if}
	{/if}
</article>

{#snippet body()}
	<span class="head">
		<span class="name">{series.name}</span>
		<span class="n">{booksLabel(series.books)}</span>
	</span>
	<span class="row">
		{#each series.stack as b, i (b.id)}
			{@render cover(b, i)}
		{/each}
		<!-- More books than the card shows: said, not drawn. -->
		{#if rest > 0}
			<span class="rest">+{rest}</span>
		{/if}
		<!-- The next book when it lies past the first few: drawn after the
		     gap, so the card still shows where the reader is. -->
		{#if beyond}
			{@render cover(beyond, series.stack.length)}
		{/if}
	</span>
{/snippet}

{#snippet cover(b: Book, i: number)}
	<!-- Each later cover sits over the one before it, as books lie on a
	     table; the reader's next one is lifted to the top and outlined. -->
	<span
		class="book"
		class:square={b.format === 'audiobook'}
		class:next={b.id === next?.id}
		style="z-index: {b.id === next?.id ? 50 : i + 1}"
		title={b.title}
	>
		<CoverArt src={b.cover_url} title={b.title} />
		{#if b.finished}
			<Tick tone="quiet" size="sm" />
		{/if}
	</span>
{/snippet}

<style>
	.card {
		position: relative;
		min-width: 0;
	}
	.face {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-3);
		padding: var(--fs-space-3);
		border: var(--fs-border);
		border-radius: var(--fs-radius-md);
		background: var(--fs-surface-raised);
		text-decoration: none;
		color: inherit;
	}
	.face:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
	.head {
		display: flex;
		align-items: baseline;
		gap: var(--fs-space-2);
		min-width: 0;
	}
	.name {
		font-weight: var(--fs-weight-medium);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.face:hover .name {
		text-decoration: underline;
		text-underline-offset: 2px;
	}
	.n {
		flex: none;
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
		font-variant-numeric: tabular-nums;
	}
	/* One height for every cover. Each after the first tucks under the edge
	   of the one before by a fifth of that height. */
	.row {
		--h: var(--fs-layout-tile);
		display: flex;
		align-items: flex-end;
	}
	.book {
		position: relative;
		flex: none;
		display: block;
		height: var(--h);
		aspect-ratio: 2 / 3;
		overflow: hidden;
		border-radius: var(--fs-radius-sm);
		background: var(--fs-surface-page);
		box-shadow: var(--fs-shadow-2);
	}
	.book + .book,
	.rest + .book {
		margin-left: calc(var(--h) * -0.2);
	}
	.book.square {
		aspect-ratio: 1;
	}
	/* The reader's next book: the one place on the card the accent marks. */
	.book.next {
		outline: var(--fs-border-mark-width) solid var(--fs-accent);
		outline-offset: -2px;
	}
	.rest {
		flex: none;
		align-self: center;
		padding: 0 var(--fs-space-3);
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
		font-variant-numeric: tabular-nums;
	}

	/* The circle in the middle of the card: see-through, so the covers read
	   through it, with a ring and a glyph that hold against any art. */
	.go {
		position: absolute;
		top: 50%;
		left: 50%;
		z-index: 60;
		transform: translate(-50%, -50%);
		display: grid;
		place-items: center;
		width: 3.25rem;
		height: 3.25rem;
		padding: 0;
		border: 1.5px solid color-mix(in srgb, var(--fs-text-primary) 70%, transparent);
		border-radius: 50%;
		background: color-mix(in srgb, var(--fs-surface-page) 45%, transparent);
		backdrop-filter: blur(4px);
		color: var(--fs-text-primary);
		cursor: pointer;
		transition: background var(--fs-dur-fast) var(--fs-ease);
	}
	.go:hover {
		background: color-mix(in srgb, var(--fs-surface-page) 70%, transparent);
	}
	.go:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
	.go svg {
		width: 1.25rem;
		height: 1.25rem;
		fill: currentColor;
	}
	@media (prefers-reduced-motion: reduce) {
		.go {
			transition: none;
		}
	}
</style>

<script lang="ts">
	// A book as a tile, for the author page and Up next.
	//
	// It MATCHES BookCard's geometry — the same 2:3 well, the same
	// blurred-fill-behind-contained-art treatment, the same spine placeholder —
	// because a reader moves between the shelf and these pages and two tile
	// shapes would read as two products.
	//
	// It does not SHARE BookCard's markup: a shelf card takes a `Book` with an
	// edition id and carries a play button and a finished mark. This card is
	// about a book by its work, which may not be on the shelf at all — Up next
	// draws a series' next book whether or not it is here — and what it has
	// instead is a state.
	//
	// A LINK when the book is here, as every card in the product is: the cover
	// and the title open its page. A book that is not here has no page, so its
	// card is not a link and says so across its art.
	import Tick from '#lib/Tick.svelte';
	import CoverArt from '#lib/CoverArt.svelte';
	import { bookHref } from '#lib/links.ts';
	import {
		absenceLabel,
		coverOf,
		mediaOf,
		releaseYear,
		type CatalogueBook
	} from '#lib/authors.svelte.ts';

	let { book }: { book: CatalogueBook } = $props();

	const cover = $derived(coverOf(book));
	const absent = $derived(absenceLabel(book));
	const href = $derived(book.edition_id ? bookHref(book.edition_id) : '');
	const media = $derived(mediaOf(book));

	// The line under the title. One line always, so a grid does not come out
	// with every other card a line shorter than its neighbour.
	const meta = $derived(releaseYear(book) || (book.has_audio ? 'Audiobook' : 'Book'));
</script>

<article class="card" class:missing={absent !== ''}>
	<div class="frame">
		{#if href}
			<a class="well fs-cover-frame" {href} aria-label={book.title}>{@render art()}</a>
		{:else}
			<div class="well fs-cover-frame">{@render art()}</div>
		{/if}
	</div>

	<!-- The caption opens the book too, as BookCard's does: the title is what a
	     reader aims at. tabindex -1 so a keyboard stops once per book, on the
	     cover. -->
	{#if href}
		<a class="block" {href} tabindex="-1">{@render caption()}</a>
	{:else}
		<div class="block">{@render caption()}</div>
	{/if}
	<!-- WHICH BOOK THIS IS: the audiobook, the ebook, or both, and which of
	     them is on the shelf. -->
	{#if media.length > 0}
		<p class="media">
			{#each media as m, i (m.medium)}
				{#if i > 0}<span aria-hidden="true"> · </span>{/if}
				<span class:held={m.held}
					>{m.label}{#if m.held}<span aria-hidden="true"> ✓</span><span class="fs-sr"
							>, on the shelf</span
						>{:else}<span class="fs-sr">, not on the shelf</span>{/if}</span
				>
			{/each}
		</p>
	{/if}
</article>

{#snippet art()}
	<!-- Our own cover route, or a spine with the title (CoverArt).
	     /api/works/{id}/cover serves the shelf's picture or fetches the one
	     the book's Hardcover record names; the browser never talks to
	     Hardcover. Dimmed for a book not on the shelf. -->
	<CoverArt src={cover} title={book.title} dim={absent !== ''} />

	{#if absent}
		<!-- ABSENCE SAID ON THE ART, in words. With the cover greyed and the
		     frame dashed, a book you do not have cannot be mistaken for one
		     you do at a glance. Real text, not aria-hidden: it is the one
		     place the state is stated. -->
		<span class="absent">{absent}</span>
	{/if}

	{#if book.state === 'have'}
		<!-- A book on the shelf is the settled case and says so once. -->
		<Tick tone="quiet" size="sm" label="On the shelf" />
	{/if}
{/snippet}

{#snippet caption()}
	<span class="title fs-clamp">
		{#if book.series_position}<span class="pos">{book.series_position}.</span>{/if}
		{book.title}
	</span>
	<span class="meta">{meta}</span>
{/snippet}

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
	/* The frame is .fs-cover-frame, BookCard's well. A catalogue book and a
	   shelf book are the same kind of object seen at different stages, so they
	   are the same tile, down to the corner. */
	.well {
		text-decoration: none;
		color: inherit;
		display: flex;
		align-items: center;
		justify-content: center;
	}

	/* Real text rather than an aria-label: a bare <span> carries no role, and
	   a label on a roleless element is not reliably announced. */

	.block {
		display: flex;
		flex-direction: column;
		gap: 0.1rem;
		min-width: 0;
	}
	.title {
		font-size: var(--fs-size-body-sm);
		font-weight: var(--fs-weight-medium);
	}
	/* A BOOK YOU DO NOT HAVE LOOKS ABSENT: its art greyed and dimmed, its
	   frame dashed, and a band across it says so; a held book is drawn as it
	   is. The title stays at full contrast either way: it is how the book is
	   found on the page. */
	.card.missing .well {
		border-style: dashed;
		background: var(--fs-surface-page);
	}
	.absent {
		position: absolute;
		left: 0;
		right: 0;
		bottom: 0;
		padding: var(--fs-space-1) var(--fs-space-2);
		background: var(--fs-surface-page);
		border-top: var(--fs-border);
		font-size: var(--fs-size-tiny);
		font-weight: var(--fs-weight-medium);
		letter-spacing: var(--fs-tracking-tiny);
		text-transform: uppercase;
		text-align: center;
		color: var(--fs-text-secondary);
	}
	.pos {
		color: var(--fs-text-tertiary);
		font-variant-numeric: tabular-nums;
	}
	.meta {
		font-size: var(--fs-size-tiny);
		color: var(--fs-text-tertiary);
	}
	/* A medium not on the shelf recedes; one that is stands at the caption's
	   own contrast, with its tick. */
	.media {
		margin: 0;
		font-size: var(--fs-size-tiny);
		color: var(--fs-text-tertiary);
	}
	.media .held {
		color: var(--fs-text-secondary);
		font-weight: var(--fs-weight-medium);
	}
	.well:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
	.block {
		text-decoration: none;
		color: inherit;
	}
	a.block:hover .title {
		text-decoration: underline;
		text-underline-offset: 2px;
	}
</style>

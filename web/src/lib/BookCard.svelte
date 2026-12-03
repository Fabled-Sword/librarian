<script lang="ts">
	import { subtitle, type Book } from './catalogue.svelte';
	import Tick from '#lib/Tick.svelte';
	import ProgressBar from './ProgressBar.svelte';
	import { player } from './player.svelte';
	import CoverArt from './CoverArt.svelte';
	import { bookHref, readHref } from '#lib/links.ts';

	let { book }: { book: Book } = $props();

	// An audiobook is played here; an ebook is opened in the reader.
	const playable = $derived(book.format === 'audiobook');
	const readable = $derived(book.format === 'ebook');
	const isThisOne = $derived(player.book?.id === book.id);

	// Two lines of title and one of byline, ALWAYS. Half these books have no
	// author until a metadata provider has been asked, and letting the block
	// size itself gives a grid where every other card is a line shorter than
	// its neighbour.
	//
	// No empty-string fallback: subtitle is total — it names the format when
	// it has nothing else to say, so there is no blank line left to guard
	// against.
	const by = $derived(subtitle(book));
</script>

<article class="card">
	<div class="frame">
		<a class="well fs-cover-frame" href={bookHref(book.id)} aria-label={book.title}>
			<!-- The cover whole, or a spine with the title: CoverArt's look,
			     shared with every other place a book is drawn. -->
			<CoverArt src={book.cover_url} title={book.title} />

			{#if book.finished}
				<!-- Top LEFT, because the review flag owns the right corner and a
				     book can be both: one the engine was unsure about is still a
				     book you have read. Answers "which of these have I read"
				     across a whole shelf without opening anything. -->
				<Tick label="Read" />
			{/if}

			{#if book.status && book.status !== 'confirmed'}
				<!-- A book the engine was unsure about must not look identical to
				     one it was certain of, even at a glance across a full shelf. -->
				<span class="flag" title="Needs review">
					<svg viewBox="0 0 16 16" aria-hidden="true">
						<path d="M8 1.5 15 14H1z" />
						<rect class="bang" x="7.25" y="6" width="1.5" height="4" />
						<rect class="bang" x="7.25" y="11" width="1.5" height="1.5" />
					</svg>
					<!-- Real text rather than an aria-label: a bare <span> carries
					     no role, and a label on a roleless element is not reliably
					     announced. This is, and it costs nothing to see. -->
					<span class="fs-sr">Needs review</span>
				</span>
			{/if}

			<!-- Decorative, inside the link: the card already goes to the one place
			     there is to go, and a second interactive element with the same
			     target would be two tab stops for one action. -->
			<span class="open" aria-hidden="true">
				<svg viewBox="0 0 16 16">
					<path d="M6 3.5 10.5 8 6 12.5" />
				</svg>
			</span>
		</a>

		{#if playable}
			<!-- A real action, and therefore a real button — OUTSIDE the link,
			     because a button inside an anchor is invalid markup, and
			     because playing a book is not the same as opening its page.

			     Revealed on hover, on :focus-within so a keyboard can reach it,
			     and unconditionally where there is no hover at all. It also
			     stays visible while THIS book is the one playing, so a glance
			     across the shelf shows where you are. -->
			<button
				class="act"
				class:on={isThisOne}
				onclick={() => (isThisOne ? player.toggle() : player.open(book))}
				aria-label={isThisOne && player.playing ? `Pause ${book.title}` : `Play ${book.title}`}
			>
				{#if isThisOne && player.playing}
					<svg viewBox="0 0 16 16">
						<rect x="4" y="3" width="3" height="10" />
						<rect x="9" y="3" width="3" height="10" />
					</svg>
				{:else}
					<svg viewBox="0 0 16 16"><path d="M5 3l8 5-8 5z" /></svg>
				{/if}
			</button>
		{:else if readable}
			<!-- The reader, where they left off. A full load, as the book page's
			     Read is: the reader's page is served under an enforced script
			     policy (web/embed.go), and only a fresh document gets it. -->
			<a class="act" href={readHref(book.id)} data-sveltekit-reload aria-label="Read {book.title}">
				<svg viewBox="0 0 16 16">
					<path
						d="M1.5 3.5c2.2-.8 4.4-.6 6 .8v9c-1.6-1.2-3.8-1.4-6-.6zM14.5 3.5c-2.2-.8-4.4-.6-6 .8v9c1.6-1.2 3.8-1.4 6-.6z"
					/>
				</svg>
			</a>
		{/if}
	</div>

	<div class="block">
		<span class="title fs-clamp">{book.title}</span>
		<span class="by">{by}</span>
		{#if book.progress_pct}
			<!-- Only where progress is the point. A bar reading zero on every
			     unstarted book would be noise across a whole library. -->
			<div class="played">
				<ProgressBar
					thin
					value={Math.round(book.progress_pct)}
					label="{Math.round(book.progress_pct)}% through"
				/>
			</div>
			{#if book.progress_label}
				<span class="where" title={book.progress_label}>{book.progress_label}</span>
			{/if}
		{/if}
	</div>
</article>

<style>
	.card {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
		min-width: 0;
	}

	/* The positioning context for the play button: it must sit over the ART,
	   not over the card, and a button cannot live inside the <a> that wraps
	   the art. */
	.frame {
		position: relative;
	}

	.act {
		position: absolute;
		left: var(--fs-space-2);
		bottom: var(--fs-space-2);
		display: flex;
		padding: var(--fs-space-2);
		border: none;
		border-radius: var(--fs-radius-pill);
		background: var(--fs-accent);
		cursor: pointer;
		opacity: 0;
		transform: translateY(4px);
		transition:
			opacity var(--fs-dur-fast) var(--fs-ease),
			transform var(--fs-dur-fast) var(--fs-ease);
	}
	.act svg {
		width: 0.875rem;
		height: 0.875rem;
		fill: var(--fs-text-on-action);
	}
	.frame:hover .act,
	.frame:focus-within .act,
	.act.on {
		opacity: 1;
		transform: none;
	}
	@media (hover: none) {
		.act {
			opacity: 1;
			transform: none;
		}
	}
	.act:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
	@media (prefers-reduced-motion: reduce) {
		.act {
			transition: none;
		}
	}

	/* 2:3 — the trade book trim, and the shape people read as "a book". Every
	   card is this whatever its art is, which is what makes a mixed library of
	   square audiobook covers and 1600x2560 ebook jackets read as one shelf. */
	.well {
		text-decoration: none;
		color: inherit;
	}
	.well:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}

	/* Same badge treatment as .flag, opposite corner. Kept as two rules rather
	   than one shared class plus a modifier: they differ in edge, in fill vs
	   stroke, and in nothing else worth abstracting over. */

	.flag {
		position: absolute;
		top: var(--fs-space-2);
		right: var(--fs-space-2);
		display: flex;
		padding: var(--fs-space-1);
		border-radius: var(--fs-radius-pill);
		background: var(--fs-surface-raised);
		box-shadow: var(--fs-shadow-1);
	}
	.flag svg {
		width: 0.875rem;
		height: 0.875rem;
		fill: var(--fs-accent);
	}
	.flag .bang {
		fill: var(--fs-surface-raised);
	}

	/* Present to assistive tech and to a test, absent to the eye. Not
	   display:none, which removes it from the accessibility tree too. */

	.open {
		position: absolute;
		right: var(--fs-space-2);
		bottom: var(--fs-space-2);
		display: flex;
		padding: var(--fs-space-2);
		border-radius: var(--fs-radius-pill);
		background: var(--fs-surface-raised);
		box-shadow: var(--fs-shadow-2);
		opacity: 0;
		transform: translateY(4px);
		transition:
			opacity var(--fs-dur-fast) var(--fs-ease),
			transform var(--fs-dur-fast) var(--fs-ease);
	}
	.well:hover .open,
	.well:focus-visible .open {
		opacity: 1;
		transform: none;
	}
	/* Hover is not available on a touch screen, and an affordance nobody can
	   reveal is an affordance that does not exist. */
	@media (hover: none) {
		.open {
			opacity: 1;
			transform: none;
		}
	}
	.open svg {
		width: 0.875rem;
		height: 0.875rem;
		fill: none;
		stroke: var(--fs-text-primary);
		stroke-width: 2;
		stroke-linecap: round;
		stroke-linejoin: round;
	}
	@media (prefers-reduced-motion: reduce) {
		.open {
			transition: none;
		}
	}

	.block {
		display: flex;
		flex-direction: column;
		min-width: 0;
	}
	.title {
		font-size: var(--fs-size-body-sm);
		font-weight: var(--fs-weight-medium);
		line-height: var(--fs-leading-body);
		/* Exactly two lines, always: min-height holds the box open for a
		   one-line title so the row below it does not sit higher on some cards
		   than others. */
		min-height: calc(2 * var(--fs-size-body-sm) * 1.4);
	}
	.played {
		margin-top: var(--fs-space-2);
	}
	/* Where in the book, on the Continuing shelf: "Chapter 3", "page 12 of 300". */
	.where {
		margin-top: var(--fs-space-1);
		font-size: var(--fs-size-label);
		color: var(--fs-text-secondary);
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.by {
		font-size: var(--fs-size-body-sm);
		line-height: var(--fs-leading-body);
		color: var(--fs-text-secondary);
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
</style>

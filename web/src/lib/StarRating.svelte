<script lang="ts" module>
	/** A reader's rating of a book, as the book page reads it. */
	export type MyRating = {
		/** Half stars, 0.5 to 5; 0 is none. */
		rating: number;
		/** Their review in their words, and whether it gives the book away. */
		review?: string;
		spoilers?: boolean;
		/** Their own Hardcover's, when they read their shelves back. */
		on_hardcover?: number;
		/** pending | sent, when it goes to Hardcover. */
		hardcover?: string;
		/** Why it did not go, or why it is waiting. */
		result?: string;
	};

	/** A rating in words: "4½ stars", "1 star", "½ star". */
	export function starWords(v: number): string {
		const whole = Math.floor(v);
		const said = `${whole > 0 ? whole : ''}${v % 1 ? '½' : ''}`;
		return `${said} ${v === 1 || v === 0.5 ? 'star' : 'stars'}`;
	}
</script>

<script lang="ts">
	import { api, messageFor } from '#lib/api.ts';
	import Fold from '#lib/Fold.svelte';

	// Five stars, each two halves, because Hardcover takes half stars. Ten
	// radios underneath, so the keyboard and a screen reader get a plain
	// choice of ten; the stars are only how it looks.
	//
	// A REVIEW beside them, saved apart — the PUT names only what changed — and
	// sent with the rating when the reader's Hardcover sign-in allows it.
	let { bookID, mine }: { bookID: string; mine: MyRating } = $props();

	let current = $state<MyRating | null>(null);
	const shown = $derived(current ?? mine);
	let saving = $state(false);
	let error = $state('');

	async function save(body: Record<string, unknown>, failed: string): Promise<boolean> {
		saving = true;
		error = '';
		try {
			current = await api.put<MyRating>(`/api/books/${bookID}/rating`, body);
			return true;
		} catch (err) {
			error = messageFor(err, failed);
			return false;
		} finally {
			saving = false;
		}
	}

	const rate = (rating: number | null) => save({ rating }, 'Could not save your rating.');

	let writing = $state(false);
	let draft = $state('');
	let spoilers = $state(false);

	function startReview() {
		draft = shown.review ?? '';
		spoilers = shown.spoilers ?? false;
		writing = true;
	}

	async function saveReview(review: string, givesAway: boolean) {
		if (await save({ review, spoilers: givesAway }, 'Could not save your review.')) {
			writing = false;
		}
	}

	const STARS = [1, 2, 3, 4, 5];

	/** How much of star n is filled: 0, 0.5 or 1. */
	function fill(n: number): number {
		return Math.max(0, Math.min(1, shown.rating - (n - 1)));
	}

	const hardcoverLine = $derived.by(() => {
		if (shown.hardcover === 'pending') {
			return shown.result
				? `Not sent to Hardcover yet: ${shown.result}`
				: 'Sending your rating to Hardcover…';
		}
		// What was left and why outranks "it went": a rating can go while
		// the review it came with stays here.
		if (shown.result) return shown.result;
		if (shown.hardcover === 'sent' && shown.rating > 0) return 'Your rating is on Hardcover.';
		if (shown.hardcover === 'sent' && shown.review) return 'Your review is on Hardcover.';
		return '';
	});
</script>

<fieldset class="rating" disabled={saving}>
	<legend class="fs-sr">Your rating</legend>
	<div class="stars">
		{#each STARS as n (n)}
			<span class="star" class:half={fill(n) === 0.5} class:full={fill(n) === 1}>
				<svg viewBox="0 0 16 16" aria-hidden="true">
					<defs>
						<clipPath id={`half-${bookID}-${n}`}
							><rect x="0" y="0" width="8" height="16" /></clipPath
						>
					</defs>
					<path
						class="outline"
						d="M8 1.5l1.9 4.2 4.6.5-3.4 3.1 1 4.5L8 11.5l-4.1 2.3 1-4.5L1.5 6.2l4.6-.5z"
					/>
					<path
						class="filled"
						clip-path={fill(n) === 0.5 ? `url(#half-${bookID}-${n})` : undefined}
						d="M8 1.5l1.9 4.2 4.6.5-3.4 3.1 1 4.5L8 11.5l-4.1 2.3 1-4.5L1.5 6.2l4.6-.5z"
					/>
				</svg>
				{#each [n - 0.5, n] as v (v)}
					<label class:left={v % 1 !== 0}>
						<input
							class="fs-sr"
							type="radio"
							name={`rating-${bookID}`}
							value={v}
							checked={shown.rating === v}
							onchange={() => rate(v)}
						/>
						<span class="fs-sr">{starWords(v)}</span>
					</label>
				{/each}
			</span>
		{/each}
	</div>
	{#if shown.rating > 0}
		<span class="said muted">{starWords(shown.rating)}</span>
		<button type="button" class="fs-btn fs-btn--ghost clear" onclick={() => rate(null)}>
			Clear
		</button>
	{/if}
</fieldset>
{#if writing}
	<form
		class="review"
		onsubmit={(e) => {
			e.preventDefault();
			saveReview(draft, spoilers);
		}}
	>
		<div class="fs-field">
			<label for={`review-${bookID}`}>Your review</label>
			<textarea
				id={`review-${bookID}`}
				class="fs-input"
				rows="5"
				maxlength="20000"
				bind:value={draft}></textarea>
		</div>
		<label class="fs-check">
			<input type="checkbox" bind:checked={spoilers} />
			It gives the book away
		</label>
		<div class="fs-actions">
			<button class="fs-btn" disabled={saving}>{saving ? 'Saving…' : 'Save review'}</button>
			<button type="button" class="fs-btn fs-btn--ghost" onclick={() => (writing = false)}
				>Cancel</button
			>
		</div>
	</form>
{:else if shown.review}
	{#if shown.spoilers}
		<!-- Folded, so the page does not give the book away to whoever opens
		     it — the reader included, rereading their own words later. -->
		<Fold label="Your review — it gives the book away">
			<p class="text">{shown.review}</p>
		</Fold>
	{:else}
		<p class="review text">{shown.review}</p>
	{/if}
	<div class="fs-actions">
		<button class="fs-btn fs-btn--ghost fs-btn--compact" disabled={saving} onclick={startReview}
			>Edit review</button
		>
		<button
			class="fs-btn fs-btn--ghost fs-btn--compact"
			disabled={saving}
			onclick={() => saveReview('', false)}>Remove review</button
		>
	</div>
{:else}
	<div class="fs-actions">
		<button class="fs-btn fs-btn--ghost fs-btn--compact" disabled={saving} onclick={startReview}
			>Write a review</button
		>
	</div>
{/if}
{#if hardcoverLine}
	<p class="muted" role="status">{hardcoverLine}</p>
{/if}
{#if shown.on_hardcover && shown.on_hardcover !== shown.rating}
	<!-- Said, never settled: neither rating is changed. -->
	<p class="muted">Your Hardcover has it at {starWords(shown.on_hardcover)}.</p>
{/if}
{#if error}
	<p class="fs-form-error" role="alert">{error}</p>
{/if}

<style>
	.rating {
		display: flex;
		align-items: center;
		gap: var(--fs-space-2);
		border: none;
		margin: 0;
		padding: 0;
	}
	.stars {
		display: inline-flex;
	}
	.star {
		position: relative;
		display: inline-flex;
		color: var(--fs-text-tertiary);
	}
	/* The accent is identity — this is yours — as the want mark's is. */
	.star.half,
	.star.full {
		color: var(--fs-accent);
	}
	svg {
		width: 1.4rem;
		height: 1.4rem;
	}
	.outline {
		fill: none;
		stroke: currentColor;
		stroke-width: var(--fs-icon-stroke);
		stroke-linejoin: round;
	}
	.filled {
		fill: none;
	}
	.star.half .filled,
	.star.full .filled {
		fill: currentColor;
	}
	/* Each half of a star is one choice: the left half is n - ½, the right n. */
	label {
		position: absolute;
		top: 0;
		bottom: 0;
		right: 0;
		width: 50%;
		cursor: pointer;
	}
	label.left {
		left: 0;
		right: auto;
	}
	label:has(input:focus-visible) {
		box-shadow: var(--fs-focus-ring);
		border-radius: var(--fs-radius-sm);
	}
	.rating:disabled label {
		cursor: default;
	}
	.clear {
		padding-block: 0;
	}
	p {
		margin: 0;
	}
	.review {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
		max-width: var(--fs-layout-prose);
	}
	/* The reader's own words, kept as they wrote them. */
	.text {
		white-space: pre-wrap;
		line-height: var(--fs-leading-body);
	}
</style>

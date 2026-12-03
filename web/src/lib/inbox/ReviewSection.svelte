<script lang="ts">
	import type { Snippet } from 'svelte';
	import AutoLoad from '#lib/AutoLoad.svelte';
	import { QUEUE_TITLES, type QueueName, type Review } from '#lib/review.svelte.ts';

	// One queue on the Review tab: its heading, how much of it is on
	// screen while not all of it is, its cards, and the next page as the
	// reader scrolls. The four queues each wrote this out.
	let {
		review,
		queue,
		what,
		children
	}: {
		review: Review;
		queue: QueueName;
		/** What a next page is, for the screen reader: "more pairs". */
		what: string;
		children: Snippet;
	} = $props();
</script>

<section id="review-{queue}">
	<h2>{QUEUE_TITLES[queue]}</h2>
	<!-- The count stays: it is information, not a control. Only the button goes
	    . -->
	{#if review.hasMore(queue)}
		<p class="more">Showing {review[queue].length} of {review.totals[queue]}.</p>
	{/if}
	{@render children()}
	<AutoLoad
		hasMore={review.hasMore(queue)}
		loading={review.loadingMore === queue}
		error={review.moreError[queue]}
		more={() => review.more(queue)}
		{what}
	/>
</section>

<style>
	section {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-3);
		margin-bottom: var(--fs-space-7, 3rem);
		/* Clear of the app header and the index strip (ReviewQueues sets
		   --rq-index) when the index jumps here. */
		scroll-margin-top: calc(
			var(--fl-header-height, 0px) + var(--rq-index, 0px) + var(--fs-space-3)
		);
	}
	/* The count above a queue. Was a flex row holding "Show more" beside the
	   text; the button is gone and this is now just a line. */
	.more {
		margin: 0 0 var(--fs-space-3);
		font-size: var(--fs-size-body-sm);
		color: var(--fs-accent);
	}
</style>

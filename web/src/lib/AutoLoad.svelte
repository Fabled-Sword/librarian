<script lang="ts">
	// The end of a paged list, which continues itself.
	//
	// A reader who has scrolled to the bottom has already said
	// what they want, and a "Show more" button asks them to say it again. So an
	// IntersectionObserver watches a sentinel below the last item and calls for
	// the next page before they arrive.
	//
	// Written ONCE and used by every paged list in the app (the shelf, the
	// catalogue, the three review queues, resolved alerts). The copy that gets
	// pasted is the one that eventually forgets to disconnect the observer, or
	// re-fires it on a failure.
	//
	// It owns the three states a load-more button carries for free:
	//   in flight  a quiet line, so a page that is not finished does not look it;
	//   finished   nothing at all — the list simply ends;
	//   failed     the error and a retry, and NO further watching.
	//
	// That last one is the trap. `hasMore` is still true after a failed page, so
	// an observer left armed re-fires on the next scroll event and a dead
	// endpoint becomes a request loop. The effect below stops on `error`, and
	// only the retry press re-arms it.

	import type { Continues } from './paged.svelte';

	/**
	 * Where the pages come from: a list that pages itself (a Paged, which
	 * carries all four), or the four given one by one — for a store that
	 * pages several lists at once (the review queues).
	 */
	type Source =
		| { list: Continues }
		| {
				list?: undefined;
				/** Whether the server has said there are more pages. */
				hasMore: boolean;
				/** A page is in flight. */
				loading: boolean;
				/**
				 * Why the LAST PAGE failed, or ''. Deliberately separate from the
				 * store's page-level error: a next page that fails must not take
				 * the list the reader is already looking at with it.
				 */
				error?: string;
				/** Fetch the next page. Expected to guard itself on hasMore/loading. */
				more: () => unknown;
		  };

	type Props = Source & {
		/** What is being loaded, for the screen reader: "more books". */
		what?: string;
		/**
		 * The scroller this list continues inside, for a strip that scrolls
		 * SIDEWAYS (the Series shelf). The viewport is the default and
		 * is right for every list that scrolls the page; a strip clipped by
		 * its own overflow needs that element as the root, because the
		 * lookahead is measured from the root's edge and a sentinel clipped
		 * by an ancestor never intersects the viewport at all.
		 */
		within?: HTMLElement;
	};

	let props: Props = $props();
	const what = $derived(props.what ?? 'more items');
	const hasMore = $derived(props.list ? props.list.hasMore : props.hasMore);
	const loading = $derived(props.list ? props.list.loadingMore : props.loading);
	const error = $derived((props.list ? props.list.moreError : props.error) ?? '');
	const more = () => (props.list ? props.list.loadMore() : props.more());

	// How far ahead of the reader to start fetching. Big enough that the next
	// page is usually there before they reach the bottom — the difference
	// between a list that just keeps going and one that stalls and jumps.
	const LOOKAHEAD = '800px';

	let sentinel: HTMLElement | undefined = $state();

	$effect(() => {
		// Nothing to watch for: the list is finished, or the last page failed
		// and the reader has to ask again.
		if (!hasMore || error !== '') return;
		// `loading` is read so this effect TEARS DOWN AND REBUILDS the observer
		// around every fetch, which is what keeps the list moving.
		//
		// An IntersectionObserver reports TRANSITIONS. Once the sentinel is in
		// view it does not fire again until it leaves and comes back — so a
		// page that lands while the sentinel is still on screen would stall the
		// list until the reader happened to scroll it out of view and back.
		// That is the normal case twice over: a page shorter than the viewport,
		// and this page's three stacked queues, where one queue's fetch makes
		// another's call a no-op that never comes again.
		//
		// A fresh observe() always delivers an initial callback with the
		// current state, so rebuilding re-primes it: still in view means fetch
		// again, out of view means wait. `more` guards against overlap.
		if (loading) return;
		const el = sentinel;
		if (!el) return;

		// `more` guards itself on hasMore && !loading, which is what this needs:
		// one scroll can intersect the sentinel several times, and the extra
		// calls have to be harmless rather than prevented here.
		const io = new IntersectionObserver(
			(entries) => {
				if (entries.some((e) => e.isIntersecting)) void more();
			},
			props.within
				? { root: props.within, rootMargin: `0px ${LOOKAHEAD}` }
				: { rootMargin: `${LOOKAHEAD} 0px` }
		);
		io.observe(el);
		return () => io.disconnect();
	});
</script>

<!-- aria-live, because a sighted reader sees rows appear and a screen-reader
     user gets no signal at all otherwise. Polite: more of a list arriving is
     never worth interrupting what is being read. -->
<div class="autoload" aria-live="polite">
	{#if error}
		<p class="fs-form-error">{error}</p>
		<button class="fs-btn fs-btn--ghost" onclick={() => more()}>Try again</button>
	{:else if loading}
		<p class="muted">Loading {what}…</p>
	{/if}

	<!-- Only while there is something to load, so a finished list leaves no
	     armed observer behind. aria-hidden: it is a tripwire, not content. -->
	{#if hasMore && error === ''}
		<div bind:this={sentinel} class="sentinel" aria-hidden="true"></div>
	{/if}
</div>

<style>
	.autoload {
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: var(--fs-space-3);
	}
	/* Spacing goes on the STATUS rather than the container, so a finished list
	   ends where its last row ends. `:empty` looked like the way to do that and
	   is not: template indentation leaves text nodes behind, so it would never
	   have matched and every finished list would carry dead padding. */
	.muted,
	.fs-form-error {
		font-size: var(--fs-size-body-sm);
		margin: var(--fs-space-5) 0 0;
	}
	.sentinel {
		/* Zero-height would still intersect, but a thin box is easier to see in
		   devtools when this misbehaves. */
		width: 100%;
		height: 1px;
	}
</style>

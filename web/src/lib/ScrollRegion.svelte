<script lang="ts">
	import { onMount, type Snippet } from 'svelte';

	/**
	 * A list that could run to hundreds of rows, held to a height of its own,
	 * so one long section does not push every other section on the
	 * page out of reach — Integrity's findings, the revoked tokens, the email
	 * log. Below it, how many rows are still out of
	 * sight, so a list that stops at the edge is not mistaken for a short one.
	 *
	 * NOT for a list that loads as you scroll (AutoLoad): that watches the
	 * page's scroll, and a box of its own would hide the end of the list from
	 * it. Nor for a page's main list, which should use the page's scroll.
	 *
	 * Focusable, and a named region, so the keyboard can scroll it and a
	 * screen reader can find it.
	 */
	let {
		label,
		max = '24rem',
		children
	}: {
		label: string;
		/** The most it grows before it scrolls. */
		max?: string;
		/** A single <ul> or <ol>: its items are what "N more" counts. */
		children: Snippet;
	} = $props();

	let box: HTMLDivElement;
	let below = $state(0);
	let bounded = $state(false);

	function measure() {
		if (!box) return;
		bounded = box.scrollHeight > box.clientHeight + 1;
		if (!bounded) {
			below = 0;
			return;
		}
		const edge = box.getBoundingClientRect().bottom;
		let n = 0;
		for (const item of box.querySelectorAll(':scope > ul > li, :scope > ol > li')) {
			if (item.getBoundingClientRect().top >= edge - 1) n++;
		}
		below = n;
	}

	onMount(() => {
		measure();
		// Rows arrive, and grow, after the first paint. Where there is no
		// ResizeObserver (a test's DOM), scrolling still measures.
		if (typeof ResizeObserver === 'undefined') return;
		const seen = new ResizeObserver(measure);
		seen.observe(box);
		for (const el of box.children) seen.observe(el);
		return () => seen.disconnect();
	});
</script>

<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
<div
	class="scroll"
	class:faded={below > 0}
	role="region"
	aria-label={label}
	tabindex={bounded ? 0 : undefined}
	style="--max: {max}"
	bind:this={box}
	onscroll={measure}
>
	{@render children()}
</div>
{#if below > 0}
	<p class="more" aria-live="polite">{below.toLocaleString()} more below</p>
{/if}

<style>
	.scroll {
		max-height: var(--max);
		overflow-y: auto;
		overscroll-behavior: contain;
		border-radius: var(--fs-radius-sm);
	}
	/* The last visible row fades, so the edge reads as "there is more". */
	.scroll.faded {
		mask-image: linear-gradient(to bottom, #000 calc(100% - 2.5rem), transparent);
	}
	.scroll:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
	.more {
		margin: var(--fs-space-1) 0 0;
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
		font-variant-numeric: tabular-nums;
	}
</style>

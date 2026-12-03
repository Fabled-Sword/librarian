<script lang="ts">
	import type { Snippet } from 'svelte';

	/**
	 * Something folded away until asked for: a service's connection
	 * fields, a provider's tuning, a section's why. The ONE disclosure in the
	 * app — HowThisWorks is this, quiet. A native <details>: it opens with the
	 * keyboard, a screen reader says whether it is open, and find-in-page
	 * reaches what is inside it.
	 *
	 * `open` is where it starts, and follows the caller when the caller's
	 * answer changes — a card whose service has no address yet opens on its
	 * fields, and folds them away once they are saved and it works. A press
	 * in between is the person's, and stands until then. Bound (bind:open),
	 * it tells the caller too: a list read only once somebody opens it.
	 *
	 * Not for a warning. Anything a person must read before pressing a button
	 * stays in the open.
	 */
	let {
		label,
		open = $bindable(false),
		quiet = false,
		children
	}: {
		label: string;
		open?: boolean;
		/** Small and secondary: a why rather than a part of the page. */
		quiet?: boolean;
		children: Snippet;
	} = $props();
</script>

<details class="fold" class:quiet bind:open>
	<summary>{label}</summary>
	<div class="body">{@render children()}</div>
</details>

<style>
	.fold.quiet {
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
	}
	summary {
		display: inline-flex;
		align-items: center;
		gap: var(--fs-space-1);
		cursor: pointer;
		list-style: none;
		border-radius: var(--fs-radius-sm);
		color: var(--fs-text-secondary);
		font-size: var(--fs-size-body-sm);
	}
	summary::-webkit-details-marker {
		display: none;
	}
	/* A chevron that turns, drawn in CSS so it needs no icon. */
	summary::before {
		content: '';
		width: 0.4rem;
		height: 0.4rem;
		border-right: 1.5px solid currentColor;
		border-bottom: 1.5px solid currentColor;
		transform: rotate(-45deg);
		transition: transform var(--fs-dur-fast) var(--fs-ease);
	}
	.fold[open] > summary::before {
		transform: rotate(45deg);
	}
	summary:hover {
		color: var(--fs-text-primary);
	}
	summary:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
	.body {
		margin-top: var(--fs-space-3);
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-3);
	}
	/* The why reads as an aside: indented under a rule, at reading width. */
	.quiet .body {
		margin-top: var(--fs-space-2);
		padding-left: var(--fs-space-3);
		border-left: var(--fs-border-mark-width) solid var(--fs-border-color);
		max-width: var(--fs-layout-prose);
		line-height: var(--fs-leading-body);
		gap: var(--fs-space-2);
	}
	.quiet .body :global(p) {
		margin: 0;
	}
	@media (prefers-reduced-motion: reduce) {
		summary::before {
			transition: none;
		}
	}
</style>

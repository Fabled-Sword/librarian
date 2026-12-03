<script lang="ts">
	import type { Snippet } from 'svelte';

	// One entry in a list beside the book — a contents line, a search match,
	// a bookmark, a note — drawn once, so the reader's lists stay alike. A
	// press goes there; `current` marks the one the reader is in.
	let {
		onclick,
		current = false,
		small = false,
		children
	}: { onclick: () => void; current?: boolean; small?: boolean; children: Snippet } = $props();
</script>

<button class="entry" class:small aria-current={current ? 'location' : undefined} {onclick}
	>{@render children()}</button
>

<style>
	.entry {
		display: block;
		width: 100%;
		text-align: left;
		padding: var(--fs-space-1) var(--fs-space-2);
		border: none;
		border-radius: var(--fs-radius-sm);
		background: transparent;
		color: var(--fs-text-secondary);
		font: inherit;
		cursor: pointer;
	}
	.entry:hover {
		background: var(--fs-surface-hover);
		color: var(--fs-text-primary);
	}
	.entry[aria-current='location'] {
		color: var(--fs-text-primary);
		font-weight: var(--fs-weight-medium);
	}
	.small {
		font-size: var(--fs-size-body-sm);
	}
</style>

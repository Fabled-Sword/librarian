<script lang="ts">
	// A FILTER YOU PRESS: one choice in a row of them — which library,
	// which reading state, which files to see. Not a status: that is
	// StatusChip.
	//
	// The accent marks which filter is on, and nothing else here — identity,
	// not action, the same rule the nav and the settings tabs follow.
	import type { Snippet } from 'svelte';

	interface Props {
		on: boolean;
		onclick: () => unknown;
		children: Snippet;
	}

	let { on, onclick, children }: Props = $props();
</script>

<button class="chip" class:on aria-pressed={on} {onclick}>{@render children()}</button>

<style>
	.chip {
		background: none;
		border: var(--fs-border);
		border-radius: var(--fs-radius-pill);
		color: var(--fs-text-secondary);
		font: inherit;
		font-size: var(--fs-size-body-sm);
		padding: var(--fs-space-1) var(--fs-space-3);
		cursor: pointer;
	}
	.chip:hover {
		color: var(--fs-text-primary);
	}
	.chip.on {
		color: var(--fs-text-primary);
		border-color: var(--fs-accent);
	}
	.chip:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
</style>

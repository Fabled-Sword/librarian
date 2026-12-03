<script module lang="ts">
	let next = 0;
</script>

<script lang="ts">
	import type { Snippet } from 'svelte';

	/**
	 * The (?) beside one setting: its explanation pops up when clicked or
	 * hovered, so the settings menus stay compact.
	 *
	 * OPENS ON A PRESS OR ON A MOUSE HOVERING, and the press is the real one:
	 * a phone has no hover, and the Android client copies this. A press
	 * keeps it open until pressed again, Escape, or a press anywhere else; a
	 * hover opens it only while the mouse is there. Focus stays on the button,
	 * so the explanation never takes the keyboard anywhere.
	 *
	 * NOT FOR A WARNING. What a setting deletes or moves is said in the open
	 * beside it; only the why lives in here. For a whole section's why, see
	 * HowThisWorks.
	 */
	let { label, children }: { label: string; children: Snippet } = $props();

	const id = `fs-helptip-${++next}`;
	let pinned = $state(false);
	let hovered = $state(false);
	const open = $derived(pinned || hovered);
	let root: HTMLSpanElement;

	function onpointerenter(e: PointerEvent) {
		if (e.pointerType === 'mouse') hovered = true;
	}

	function onpointerleave(e: PointerEvent) {
		if (e.pointerType === 'mouse') hovered = false;
	}

	function onwindowkeydown(e: KeyboardEvent) {
		if (e.key === 'Escape' && open) {
			pinned = false;
			hovered = false;
		}
	}

	function onwindowpointerdown(e: PointerEvent) {
		if (pinned && !root.contains(e.target as Node)) pinned = false;
	}
</script>

<svelte:window onkeydown={onwindowkeydown} onpointerdown={onwindowpointerdown} />

<!-- The hover is a mouse's shortcut to what the button already does; the
     keyboard and a finger reach it through the button. On the wrapper, so
     the mouse can move onto the explanation without closing it. -->
<!-- svelte-ignore a11y_no_static_element_interactions -->
<span class="helptip" bind:this={root} {onpointerenter} {onpointerleave}>
	<button
		type="button"
		class="q"
		aria-label={`About ${label}`}
		aria-expanded={open}
		aria-controls={id}
		onclick={() => {
			pinned = !pinned;
			if (!pinned) hovered = false;
		}}>?</button
	>
	{#if open}
		<span {id} class="pop" role="note">{@render children()}</span>
	{/if}
</span>

<style>
	.helptip {
		position: relative;
		display: inline-flex;
		vertical-align: middle;
	}
	.q {
		display: inline-grid;
		place-items: center;
		width: 1.25rem;
		height: 1.25rem;
		padding: 0;
		border: var(--fs-border);
		border-radius: 50%;
		background: none;
		color: var(--fs-text-secondary);
		font: inherit;
		font-size: var(--fs-size-body-sm);
		line-height: 1;
		cursor: pointer;
	}
	.q:hover,
	.q[aria-expanded='true'] {
		color: var(--fs-text-primary);
		border-color: var(--fs-border-hover);
	}
	.q:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
	/* Beneath the button, over the rows below it. Under the app header and
	   the player, which outrank everything in a page. */
	.pop {
		position: absolute;
		top: calc(100% + var(--fs-space-1));
		left: 0;
		z-index: 5;
		display: block;
		width: max-content;
		max-width: min(22rem, 80vw);
		padding: var(--fs-space-3);
		border: var(--fs-border);
		border-radius: var(--fs-radius-md);
		background: var(--fs-surface-raised);
		box-shadow: var(--fs-shadow-2);
		color: var(--fs-text-secondary);
		font-size: var(--fs-size-body-sm);
		font-weight: normal;
		line-height: var(--fs-leading-body);
		white-space: normal;
	}
</style>

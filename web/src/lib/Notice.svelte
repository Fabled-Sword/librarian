<script lang="ts">
	// ONE NOTICE: a sentence about the state of things, set apart from
	// the content around it. One component, so every notice in the app reads
	// the same.
	//
	// NOT a form error. `fs-form-error` stays for the line under a field that
	// says what is wrong with what was typed; this is for what is wrong (or
	// worth knowing) about the system.
	//
	// ROLE only when asked for: a notice that is on the page from the start is
	// read in its place, and an `alert` on every one would announce a page's
	// worth of them at once. Pass `alert` for one that appears in answer to
	// something the reader did, `status` for one that updates as it runs.
	import type { Snippet } from 'svelte';

	interface Props {
		tone?: 'info' | 'warn' | 'error';
		role?: 'alert' | 'status';
		children: Snippet;
		/** A control that deals with it — "Try again", "Open settings". */
		action?: Snippet;
	}

	let { tone = 'info', role, children, action }: Props = $props();
</script>

<div class="notice {tone}" {role}>
	<p>{@render children()}</p>
	{#if action}<div class="action">{@render action()}</div>{/if}
</div>

<style>
	.notice {
		display: flex;
		align-items: center;
		gap: var(--fs-space-3);
		flex-wrap: wrap;
		margin: 0;
		padding: var(--fs-space-2) var(--fs-space-3);
		font-size: var(--fs-size-body-sm);
		border-radius: var(--fs-radius-sm);
		border-left: var(--fs-border-mark-width) solid var(--fs-border-color);
		background: var(--fs-surface-raised);
		color: var(--fs-text-secondary);
	}
	p {
		margin: 0;
		flex: 1 1 16rem;
		min-width: 0;
	}
	.warn {
		color: var(--fs-warning);
		border-left-color: var(--fs-warning);
	}
	/* Small text, so the -fg error colour; the plain one marks the edge. */
	.error {
		color: var(--fs-error-fg);
		border-left-color: var(--fs-error);
	}
	.action {
		flex: none;
	}
</style>

<script lang="ts">
	// ONE EMPTY STATE. A list with nothing in it says so in one of two
	// sizes:
	//
	// - The PAGE's: a card with a heading, the one line that says why it is
	//   empty (flavoured voice is allowed here — the house style keeps it for
	//   the moments with nothing else to say), and the next step when there is
	//   one. It replaces `.fs-card.empty`, which five pages each styled their
	//   own way.
	// - `compact`, a SECTION's: one quiet line where the rows would be, for a
	//   part of a page that has nothing yet while the rest of it does.
	//
	// Telling different nothings apart — no libraries, nothing scanned, no
	// access — is the caller's job, and the reason this takes words rather
	// than a kind: only the page knows which nothing it is looking at.
	import type { Snippet } from 'svelte';

	interface Props {
		title?: string;
		compact?: boolean;
		children: Snippet;
		action?: Snippet;
	}

	let { title, compact = false, children, action }: Props = $props();
</script>

{#if compact}
	<p class="muted">{@render children()}</p>
{:else}
	<div class="fs-card empty">
		{#if title}<h2>{title}</h2>{/if}
		<p>{@render children()}</p>
		{#if action}<div class="action">{@render action()}</div>{/if}
	</div>
{/if}

<style>
	.empty {
		padding: var(--fs-space-6);
		text-align: center;
	}
	h2 {
		font-family: var(--fs-font-display);
		font-size: var(--fs-size-h3);
		font-weight: var(--fs-weight-medium);
		margin: 0 0 var(--fs-space-2);
	}
	p {
		margin: 0 auto;
		max-width: var(--fs-layout-prose);
		color: var(--fs-text-secondary);
	}
	.action {
		margin-top: var(--fs-space-4);
	}
	.action :global(a) {
		text-decoration: none;
	}
</style>

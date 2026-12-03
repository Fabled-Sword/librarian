<script lang="ts">
	import type { Snippet } from 'svelte';
	import Cover from './Cover.svelte';

	/**
	 * One book in a list: its cover, its name, who wrote it, a line of facts,
	 * and what you can do to it — then, under that, whatever the list has to
	 * say about it (a finding, a path). A book reads the same wherever it is
	 * listed. `href` makes the name a link to the book; otherwise it is text.
	 */
	let {
		as = 'li',
		cover,
		dim = false,
		faded = false,
		title,
		href,
		by,
		beat,
		facts,
		actions,
		children
	}: {
		as?: 'li' | 'article' | 'div';
		/** A cover route. Absent draws no cover; empty draws the spine. */
		cover?: string;
		/** The cover greyed: a book not on the shelf yet, still on its way. */
		dim?: boolean;
		/**
		 * The whole row quieter: history rather than a demand — a download
		 * check that has closed. Dimmed rather than hidden, because "has this
		 * happened before" is the first question about one that keeps stalling.
		 */
		faded?: boolean;
		title: string;
		href?: string;
		by?: string;
		/** Its place in the deal (fs-deal), from beat() in #lib/stagger. */
		beat?: number;
		/** The quiet line under the name: format, counts, a status chip. */
		facts?: Snippet;
		/** What can be done to it, at the right of the head. */
		actions?: Snippet;
		/** Anything the list says about it, under the head. */
		children?: Snippet;
	} = $props();
</script>

<svelte:element
	this={as}
	class="book-row"
	class:faded
	class:fs-deal={beat !== undefined}
	style={beat !== undefined ? `--beat: ${beat}` : undefined}
>
	<div class="head">
		{#if cover !== undefined}
			<Cover src={cover} {dim} />
		{/if}
		<div class="who">
			<span class="title"
				>{#if href}<a {href}>{title}</a>{:else}{title}{/if}</span
			>
			{#if by}<span class="by muted">{by}</span>{/if}
			{#if facts}<span class="facts">{@render facts()}</span>{/if}
		</div>
		{#if actions}
			<div class="acts">{@render actions()}</div>
		{/if}
	</div>
	{@render children?.()}
</svelte:element>

<style>
	/* --fs-border IS the whole shorthand (tokens.css), so it is the value of
	   `border` on its own. */
	.book-row {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-3);
		padding: var(--fs-space-4);
		border: var(--fs-border);
		border-radius: var(--fs-radius-md);
		background: var(--fs-surface-raised);
		min-width: 0;
	}
	.faded {
		opacity: var(--fs-disabled-opacity);
	}
	.head {
		display: flex;
		align-items: flex-start;
		gap: var(--fs-space-3);
		flex-wrap: wrap;
	}
	.who {
		flex: 1 1 14rem;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
	}
	.title {
		font-weight: var(--fs-weight-medium);
		color: var(--fs-text-primary);
		overflow-wrap: anywhere;
	}
	.title a {
		color: inherit;
	}
	.by {
		overflow-wrap: anywhere;
	}
	.facts {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--fs-space-1) var(--fs-space-2);
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
	}
	.acts {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--fs-space-2);
		margin-left: auto;
	}
</style>

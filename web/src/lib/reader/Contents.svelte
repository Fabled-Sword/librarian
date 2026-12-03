<script lang="ts">
	import type { TocItem } from './engine';
	import Entry from './Entry.svelte';
	import './reader.css';

	// The book's own contents, nested as the book nests them, with the entry
	// the reader is in marked — by href, since two entries can share a label
	// ("Chapter 1" in each book of an omnibus).
	let {
		toc,
		current,
		onpick
	}: { toc: TocItem[]; current?: string; onpick: (href: string) => void } = $props();
</script>

{#snippet entries(items: TocItem[])}
	<ol class="reader-list">
		{#each items as item, i (item.href + i)}
			<li>
				<Entry current={item.href === current} onclick={() => onpick(item.href)}>{item.label}</Entry
				>
				{#if item.subitems?.length}
					{@render entries(item.subitems)}
				{/if}
			</li>
		{/each}
	</ol>
{/snippet}

<nav aria-label="Contents">
	{#if toc.length}
		{@render entries(toc)}
	{:else}
		<p class="muted">This book has no contents.</p>
	{/if}
</nav>

<style>
	nav {
		overflow-y: auto;
		padding: var(--fs-space-2);
	}
	ol ol {
		padding-left: var(--fs-space-3);
	}
	p {
		margin: 0;
		padding: var(--fs-space-2);
	}
</style>

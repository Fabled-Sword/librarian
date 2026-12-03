<script lang="ts">
	import Entry from './Entry.svelte';
	import { through } from './engine';
	import type { Bookmark } from './marks';
	import './reader.css';

	// The reader's bookmarks in this book, in book order: a
	// press goes there, and each can be taken away. Marking a page is the
	// header's Bookmark button, so it can be done with this list closed.
	let {
		bookmarks,
		current,
		ongo,
		onremove
	}: {
		bookmarks: Bookmark[];
		/** The place the reader is at, to mark its bookmark. */
		current?: string;
		ongo: (value: string) => void;
		onremove: (b: Bookmark) => void;
	} = $props();
</script>

{#if bookmarks.length === 0}
	<p class="muted">No bookmarks in this book yet. Bookmark marks the page you are on.</p>
{:else}
	<ol class="reader-list">
		{#each bookmarks as b (b.id)}
			<li class="mark">
				<Entry current={b.value === current} onclick={() => ongo(b.value)}>
					<span class="label">
						{b.label || 'Bookmark'}{#if b.fraction !== undefined}<span class="through">
								· {through(b.fraction)}</span
							>{/if}
					</span>
					{#if b.excerpt}<span class="words">{b.excerpt}</span>{/if}
				</Entry>
				<button
					class="fs-btn fs-btn--ghost fs-btn--compact"
					aria-label={`Remove the bookmark at ${b.label || 'this place'}`}
					onclick={() => onremove(b)}>Remove</button
				>
			</li>
		{/each}
	</ol>
{/if}

<style>
	.mark {
		display: grid;
		grid-template-columns: 1fr auto;
		align-items: start;
		gap: var(--fs-space-1);
	}
	.label,
	.words {
		display: block;
	}
	.through {
		color: var(--fs-text-tertiary);
	}
	.words {
		font-size: var(--fs-size-body-sm);
	}
	p {
		margin: 0;
		padding: var(--fs-space-3);
	}
</style>

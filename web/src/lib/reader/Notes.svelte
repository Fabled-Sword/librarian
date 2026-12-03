<script lang="ts">
	import Entry from './Entry.svelte';
	import { notesDownloadHref } from '#lib/links.ts';
	import { HIGHLIGHT_FILL } from './engine';
	import type { Highlight } from './marks';
	import './reader.css';

	// The book's highlights and notes beside it: the reader's
	// own and those other readers shared, in book order. A press goes there
	// and opens it below the page; the lot downloads as Markdown, for study.
	let {
		bookID,
		highlights,
		ongo
	}: { bookID: string; highlights: Highlight[]; ongo: (h: Highlight) => void } = $props();
</script>

<div class="notes">
	{#if highlights.length === 0}
		<p class="muted">
			No highlights in this book yet. Select some text on the page to highlight it or write a note.
		</p>
	{:else}
		<ol class="reader-list">
			{#each highlights as h (h.id)}
				<li>
					<Entry small onclick={() => ongo(h)}>
						<span class="quote highlight-quote fs-clamp" style:--swatch={HIGHLIGHT_FILL[h.color]}
							>{h.excerpt || h.section || 'Highlight'}</span
						>
						{#if h.note}<span class="note">{h.note}</span>{/if}
						{#if !h.mine}<span class="by">— {h.by}</span>{:else if h.shared}<span class="by"
								>Shared</span
							>{/if}
					</Entry>
				</li>
			{/each}
		</ol>
		<p>
			<a class="fs-btn fs-btn--ghost fs-btn--compact" href={notesDownloadHref(bookID)} download
				>Download as Markdown</a
			>
		</p>
	{/if}
</div>

<style>
	.quote,
	.note,
	.by {
		display: block;
	}
	.quote {
		--lines: 3;
	}
	.note {
		margin-top: var(--fs-space-1);
		color: var(--fs-text-primary);
		white-space: pre-wrap;
	}
	.by {
		margin-top: var(--fs-space-1);
		color: var(--fs-text-tertiary);
	}
	p {
		margin: 0;
		padding: var(--fs-space-3);
	}
</style>

<script lang="ts">
	import { api } from '#lib/api.ts';
	import { notesDownloadHref, readHref } from '#lib/links.ts';
	import { HIGHLIGHT_FILL } from './engine';
	import type { Highlight } from './marks';
	import './reader.css';

	// "Notes on this book" on its page: the reader's own
	// highlights and notes and those other readers shared, in book order, to
	// read without opening the book — and to download for study. Absent until
	// there is one.
	let { bookID }: { bookID: string } = $props();

	let highlights = $state<Highlight[]>([]);

	$effect(() => {
		let gone = false;
		api
			.get<{ highlights: Highlight[] }>(`/api/books/${bookID}/highlights`)
			.then((r) => {
				if (!gone) highlights = r.highlights ?? [];
			})
			.catch(() => {
				// Quiet: the page is about the book, and the reader shows the
				// notes, or why they could not load, where they were made.
			});
		return () => {
			gone = true;
		};
	});
</script>

{#if highlights.length}
	<section class="fs-section" aria-labelledby="book-notes">
		<h2 class="fs-subhead" id="book-notes">Notes on this book</h2>
		<ol>
			{#each highlights as h (h.id)}
				<li>
					{#if h.section}<p class="section">{h.section}</p>{/if}
					{#if h.excerpt}<blockquote
							class="highlight-quote"
							style:--swatch={HIGHLIGHT_FILL[h.color]}
						>
							{h.excerpt}
						</blockquote>{/if}
					{#if h.note}<p class="note">{h.note}</p>{/if}
					{#if !h.mine}<p class="by">— {h.by}</p>{:else if h.shared}<p class="by">
							Shared with this book's readers
						</p>{/if}
				</li>
			{/each}
		</ol>
		<p class="fs-actions">
			<a class="fs-btn fs-btn--ghost fs-btn--compact" href={readHref(bookID)} data-sveltekit-reload
				>Open in the reader</a
			>
			<a class="fs-btn fs-btn--ghost fs-btn--compact" href={notesDownloadHref(bookID)} download
				>Download as Markdown</a
			>
		</p>
	</section>
{/if}

<style>
	ol {
		list-style: none;
		margin: var(--fs-space-3) 0;
		padding: 0;
		display: grid;
		gap: var(--fs-space-4);
		max-width: 70ch;
	}
	p {
		margin: 0;
	}
	.section,
	.by {
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-tertiary);
	}
	blockquote {
		margin: var(--fs-space-1) 0;
		color: var(--fs-text-secondary);
	}
	.note {
		white-space: pre-wrap;
	}
</style>

<script lang="ts">
	import { beat } from '#lib/stagger.ts';
	import Tick from '#lib/Tick.svelte';
	import CoverArt from '#lib/CoverArt.svelte';
	import { bookHref } from '#lib/links.ts';
	import { api } from '#lib/api.ts';
	import type { Book, SeriesPlace } from '#lib/catalogue.svelte.ts';

	// `format` is the book this strip sits under: an ebook's page lists the
	// series' ebooks, an audiobook's its audiobooks. The same title in
	// the other format beside it read as a duplicate, and a reader after one
	// format is the ordinary case.
	let { place, currentID, format }: { place: SeriesPlace; currentID: string; format: string } =
		$props();

	let books = $state<Book[]>([]);

	// Silently on failure, like CoverPicker. This is context beside a book that
	// already rendered — an error banner here would report a problem about
	// something the reader did not ask for.
	$effect(() => {
		let cancelled = false;
		(async () => {
			try {
				const res = await api.get<{ items: Book[] }>(
					`/api/series/${place.id}/books?format=${encodeURIComponent(format)}`
				);
				if (!cancelled) books = res.items;
			} catch {
				if (!cancelled) books = [];
			}
		})();
		return () => {
			cancelled = true;
		};
	});

	// Nothing to show when the series holds only the book you are looking at.
	// A strip of one is a heading over a card the reader is already on.
	const others = $derived(books.filter((b) => b.id !== currentID));
</script>

{#if others.length > 0}
	<section class="fs-section">
		<h2 class="fs-subhead">More in {place.name}</h2>
		<ol>
			{#each books as b, index (b.id)}
				{@const here = b.id === currentID}
				<li class:here class="fs-deal" style="--beat: {beat(index)}">
					<!-- The current book is present but not a link: removing it would
					     make the strip a list of "other books" with a gap where you
					     are, and a link to the page you are on is a dead control. -->
					<svelte:element
						this={here ? 'span' : 'a'}
						class="item"
						href={here ? undefined : bookHref(b.id)}
						aria-current={here ? 'page' : undefined}
					>
						<span class="well fs-cover-frame">
							<!-- Whole, not cropped (CoverArt). -->
							<CoverArt src={b.cover_url} title={b.title} />
							{#if b.finished}
								<Tick size="xs" label="Read" />
							{/if}
						</span>
						<span class="label">
							<!-- The position as the SOURCE gave it: "1-2" and
							     "0.3; 3.4; 3.5" are real values here. Rendering a
							     number would lose a range that means two books. -->
							{#if b.series?.[0]?.position}<span class="no">{b.series[0].position}</span>{/if}
							<span class="name fs-clamp">{b.title}</span>
						</span>
					</svelte:element>
				</li>
			{/each}
		</ol>
	</section>
{/if}

<style>
	/* An ordered list because a series IS an order, and the position numbers
	   are its own rather than the browser's. */
	ol {
		display: flex;
		gap: var(--fs-space-3);
		margin: 0;
		padding: 0 0 var(--fs-space-2);
		list-style: none;
		overflow-x: auto;
	}
	li {
		flex: 0 0 6.5rem;
	}

	.item {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
		text-decoration: none;
		color: inherit;
	}
	.item:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
		border-radius: var(--fs-radius-sm);
	}

	/* The book you are on keeps its place in the run and is marked, so the
	   strip reads as "where this one sits" rather than as a list of others. */
	.here .well {
		outline: var(--fs-border-mark-width) solid var(--fs-accent);
		outline-offset: 1px;
	}

	.label {
		display: flex;
		gap: var(--fs-space-1);
		font-size: var(--fs-size-tiny);
		line-height: var(--fs-leading-body);
	}
	.no {
		flex: none;
		color: var(--fs-text-secondary);
		font-variant-numeric: tabular-nums;
	}

	/* Present to assistive tech and to a test, absent to the eye. */
</style>

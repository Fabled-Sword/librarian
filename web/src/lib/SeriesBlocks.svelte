<script lang="ts">
	// A person's books grouped into their series, standalones last (blocksOf),
	// each group under the series' name and its count, ruled off from the
	// next. `level` is the heading level the series names take in the page's
	// outline.
	import CatalogueBookCard from './CatalogueBookCard.svelte';
	import type { BookBlock } from './authors.svelte';
	import { seriesHref } from './links';
	import { beat } from './stagger';

	let { blocks, level }: { blocks: BookBlock[]; level: 2 | 3 } = $props();
	const tag = $derived(`h${level}`);
</script>

<!-- `.group`, NOT `.block`: CatalogueBookCard uses that name for its own text
     block, and Svelte scopes styles but leaves the class attribute alone, so a
     test or a stylesheet reaching for one would find both. -->
{#each blocks as block (block.series || '\u0000standalone')}
	<div class="group">
		{#if block.series}
			<div class="series-row">
				<svelte:element this={tag} class="fs-eyebrow">
					{#if block.seriesId}
						<a href={seriesHref(block.seriesId)}>{block.series}</a>
					{:else}
						{block.series}
					{/if}
				</svelte:element>
				<span class="muted n">{block.books.length}</span>
			</div>
		{:else if blocks.length > 1}
			<!-- Only worth a heading when there is a series above it to tell these
			     apart from. A run of standalones alone needs no label saying so. -->
			<div class="series-row">
				<svelte:element this={tag} class="fs-eyebrow">In no series</svelte:element>
				<span class="muted n">{block.books.length}</span>
			</div>
		{/if}
		<ul class="fs-tiles">
			{#each block.books as b, index (b.id)}
				<li class="fs-deal" style="--beat: {beat(index)}">
					<CatalogueBookCard book={b} />
				</li>
			{/each}
		</ul>
	</div>
{/each}

<style>
	/* Each series is its own block, separated by a rule rather than nested in a
	   second card: two levels of panel read as clutter, and the grid below each
	   heading already shows where the group ends. */
	.group + .group {
		margin-top: var(--fs-space-5);
		padding-top: var(--fs-space-5);
		border-top: var(--fs-border);
	}
	.series-row {
		display: flex;
		align-items: center;
		gap: var(--fs-space-2);
		margin: 0 0 var(--fs-space-3);
	}
	.n {
		font-family: var(--fs-font-body);
		font-size: var(--fs-size-body-sm);
		font-variant-numeric: tabular-nums;
	}
</style>

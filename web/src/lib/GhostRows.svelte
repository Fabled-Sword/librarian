<script lang="ts">
	// A list's outline while it loads: cards in the shape of what is
	// coming rather than "Loading…", so the page does not jump when the rows
	// land. `cover` leaves room for a Cover so a list of books keeps its
	// left edge where the real rows will put it. `flat` is for a list whose
	// rows are ruled lines inside one card rather than cards of their own.
	let {
		count = 4,
		cover = false,
		flat = false,
		label = 'Loading'
	}: { count?: number; cover?: boolean; flat?: boolean; label?: string } = $props();
</script>

<ul class="fs-list" class:flat aria-busy="true" aria-label={label}>
	{#each Array.from({ length: count }, (_, i) => i) as i (i)}
		<li class="ghost-row fs-deal" style="--beat: {i}">
			{#if cover}
				<span class="ghost-cover fs-ghost"></span>
			{/if}
			<span class="lines">
				<span class="fs-ghost title"></span>
				<span class="fs-ghost facts"></span>
			</span>
		</li>
	{/each}
</ul>

<style>
	.ghost-row {
		display: flex;
		gap: var(--fs-space-3);
		align-items: flex-start;
		padding: var(--fs-space-3);
		border: var(--fs-border);
		border-radius: var(--fs-radius-md);
		background: var(--fs-surface-raised);
	}
	.flat {
		gap: 0;
	}
	.flat .ghost-row {
		border: none;
		border-top: var(--fs-border);
		border-radius: 0;
		background: none;
		padding-inline: 0;
	}
	/* Ruled BETWEEN rows: the card or dropdown around them is the edge. */
	.flat .ghost-row:first-child {
		border-top: none;
	}
	.ghost-cover {
		width: var(--fs-layout-thumb);
		height: auto;
		aspect-ratio: 2 / 3;
		flex: none;
	}
	.lines {
		flex: 1;
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
	}
	.title {
		width: 40%;
		height: 1rem;
	}
	.facts {
		width: 65%;
	}
</style>

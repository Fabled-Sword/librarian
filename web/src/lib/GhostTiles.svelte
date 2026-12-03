<script lang="ts">
	// A grid's outline while it loads — GhostRows' twin for the
	// pages that lay their cards out as tiles. `ratio` is the tile's picture:
	// 2/3 for a book, 1 for an author's portrait. `min` matches the grid's own
	// column minimum so the ghosts wrap where the real tiles will.
	let {
		count = 8,
		ratio = '2 / 3',
		min = '9rem',
		label = 'Loading'
	}: { count?: number; ratio?: string; min?: string; label?: string } = $props();
</script>

<ul class="tiles" style="--min: {min}" aria-busy="true" aria-label={label}>
	{#each Array.from({ length: count }, (_, i) => i) as i (i)}
		<li class="fs-stack fs-stack--2 fs-deal" style="--beat: {i}">
			<span class="fs-ghost pic" style="aspect-ratio: {ratio}"></span>
			<span class="fs-ghost line"></span>
		</li>
	{/each}
</ul>

<style>
	.tiles {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		gap: var(--fs-space-5) var(--fs-space-4);
		grid-template-columns: repeat(auto-fill, minmax(var(--min), 1fr));
	}
	.pic {
		height: auto;
		width: 100%;
		border-radius: var(--fs-radius-md);
	}
	.line {
		width: 70%;
	}
</style>

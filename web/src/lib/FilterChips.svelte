<script lang="ts">
	// A row of FilterChips choosing one of several: which library, where you
	// are with a book. The chip for `chosen` is on; pressing another calls
	// onchoose with its id.
	import FilterChip from './FilterChip.svelte';

	let {
		label,
		choices,
		chosen,
		onchoose
	}: {
		/** What the row chooses, for a screen reader: "Choose a library". */
		label: string;
		choices: readonly { id: string; label: string }[];
		chosen: string;
		onchoose: (id: string) => unknown;
	} = $props();
</script>

<nav class="fs-filters" aria-label={label}>
	{#each choices as c (c.id)}
		<FilterChip on={chosen === c.id} onclick={() => onchoose(c.id)}>{c.label}</FilterChip>
	{/each}
</nav>

<script lang="ts" generics="Sort extends string">
	// "Sort by" and a select of the ways a page's list can be ordered, for a
	// PageHeader's actions. onchange gets the id of the order chosen.
	let {
		value,
		sorts,
		onchange
	}: {
		value: Sort;
		sorts: readonly { id: Sort; label: string }[];
		onchange: (sort: Sort) => unknown;
	} = $props();
</script>

<label class="sort">
	<span class="muted">Sort by</span>
	<select class="fs-input" {value} onchange={(e) => onchange(e.currentTarget.value as Sort)}>
		{#each sorts as s (s.id)}
			<option value={s.id}>{s.label}</option>
		{/each}
	</select>
</label>

<style>
	.sort {
		display: inline-flex;
		align-items: center;
		gap: var(--fs-space-2);
		font-size: var(--fs-size-body-sm);
	}
</style>

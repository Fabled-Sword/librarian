<script lang="ts">
	// What one person may do in one library, as one row: who or what it is,
	// then two ticks, Can see and, on top of it, Can manage. The same row in a
	// library's sharing panel (a row per person), under a person in People (a
	// row per library) and in a new invite (a row per library).
	//
	// `access` is null for no access, false for seeing the library, true for
	// managing it; onchange is given the same. `label` names the pair of ticks
	// for a screen reader, since every row's ticks read "Can see".
	import type { Snippet } from 'svelte';

	let {
		access,
		label,
		onchange,
		children
	}: {
		access: boolean | null;
		label: string;
		onchange: (next: boolean | null) => unknown;
		children: Snippet;
	} = $props();
</script>

<div class="grant">
	<span>{@render children()}</span>
	<div class="fs-actions" role="group" aria-label={label}>
		<label class="fs-check fs-check--quiet">
			<input
				type="checkbox"
				checked={access !== null}
				onchange={(e) => onchange(e.currentTarget.checked ? false : null)}
			/>
			Can see
		</label>
		<label class="fs-check fs-check--quiet">
			<input
				type="checkbox"
				checked={access === true}
				disabled={access === null}
				onchange={(e) => onchange(e.currentTarget.checked)}
			/>
			Can manage
		</label>
	</div>
</div>

<style>
	.grant {
		display: flex;
		justify-content: space-between;
		align-items: center;
		gap: var(--fs-space-4);
		flex-wrap: wrap;
		font-size: var(--fs-size-body-sm);
	}
</style>

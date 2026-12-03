<script lang="ts">
	import { percent } from '#lib/format.ts';

	/**
	 * How far along something is, as a thin bar. A download, a book,
	 * a reading goal: the same bar, so "how far" reads alike everywhere.
	 *
	 * `thin` is the hairline under a shelf card's title: how far through a
	 * book the reader is, in the accent, because it is theirs rather than
	 * something the app is doing. Every other bar is the plain one.
	 */
	let {
		value,
		max = 100,
		label,
		thin = false
	}: { value: number; max?: number; label: string; thin?: boolean } = $props();

	const pct = $derived(max > 0 ? percent(value / max) : 0);
</script>

<div
	class="bar"
	class:thin
	role="progressbar"
	aria-label={label}
	aria-valuemin={0}
	aria-valuemax={max}
	aria-valuenow={Math.min(value, max)}
>
	<span style="width: {pct}%"></span>
</div>

<style>
	.bar {
		height: 6px;
		border-radius: var(--fs-radius-sm);
		background: var(--fs-surface-hover);
		overflow: hidden;
	}
	.bar span {
		display: block;
		height: 100%;
		background: var(--fs-action-primary);
		transition: width var(--fs-dur-slow) var(--fs-ease);
	}
	.thin {
		height: 2px;
		border-radius: 1px;
	}
	.thin span {
		background: var(--fs-accent);
	}
</style>

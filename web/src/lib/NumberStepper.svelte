<script lang="ts">
	import Icon from '#lib/Icon.svelte';

	// A number with a − and a + either side of it. A phone's number box has no
	// spinner, and its keyboard covers the page to change 1 to 2. The box
	// still takes a typed number; the buttons step it, and stop at the bounds
	// rather than letting the server refuse the save.
	//
	// The buttons are the app's tap size on a coarse pointer (44px), and
	// compact beside a mouse.

	let {
		value = $bindable(),
		id,
		label,
		min,
		max,
		step = 1,
		disabled = false
	}: {
		/** null while the box is empty, as a number input binds it. */
		value: number | null | undefined;
		id?: string;
		/** What the number is: the buttons say "Less <label>" and "More <label>". */
		label: string;
		min?: number | string;
		max?: number | string;
		/** What one press moves it by. Typing is never held to it. */
		step?: number;
		disabled?: boolean;
	} = $props();

	const bound = (b: number | string | undefined) =>
		b === undefined || b === '' || !Number.isFinite(Number(b)) ? undefined : Number(b);
	const lo = $derived(bound(min));
	const hi = $derived(bound(max));
	const known = $derived(typeof value === 'number' && Number.isFinite(value));

	// Decimals the step carries, so 0.85 + 0.05 is 0.9 and not 0.8999999.
	const places = $derived((String(step).split('.')[1] ?? '').length);

	function nudge(dir: 1 | -1) {
		const from = known ? (value as number) : (lo ?? 0);
		let next = Number((from + dir * step).toFixed(places));
		if (lo !== undefined) next = Math.max(lo, next);
		if (hi !== undefined) next = Math.min(hi, next);
		value = next;
	}
</script>

<div class="stepper" class:disabled>
	<button
		type="button"
		aria-label="Less {label}"
		disabled={disabled || (known && lo !== undefined && (value as number) <= lo)}
		onclick={() => nudge(-1)}
	>
		<Icon name="minus" />
	</button>
	<input
		{id}
		type="number"
		inputmode="decimal"
		min={lo}
		max={hi}
		step="any"
		{disabled}
		bind:value
	/>
	<button
		type="button"
		aria-label="More {label}"
		disabled={disabled || (known && hi !== undefined && (value as number) >= hi)}
		onclick={() => nudge(1)}
	>
		<Icon name="plus" />
	</button>
</div>

<style>
	.stepper {
		display: inline-flex;
		align-items: stretch;
		background: var(--fs-surface-page);
		border: var(--fs-border);
		border-radius: var(--fs-radius-md);
		overflow: hidden;
		transition: box-shadow var(--fs-dur-fast) var(--fs-ease);
	}
	.stepper:focus-within {
		box-shadow: var(--fs-focus-ring);
	}
	.disabled {
		opacity: var(--fs-disabled-opacity);
	}
	input {
		width: 5.5rem;
		min-width: 0;
		padding: var(--fs-space-2) var(--fs-space-1);
		border: 0;
		background: transparent;
		color: var(--fs-text-primary);
		font-family: var(--fs-font-body);
		font-size: var(--fs-size-body);
		text-align: center;
		appearance: textfield;
		-moz-appearance: textfield;
	}
	input:focus {
		outline: none;
	}
	input::-webkit-outer-spin-button,
	input::-webkit-inner-spin-button {
		appearance: none;
		margin: 0;
	}
	button {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 2.25rem;
		padding: 0;
		border: 0;
		background: var(--fs-surface-hover);
		color: var(--fs-text-primary);
		cursor: pointer;
		transition: background var(--fs-dur-fast) var(--fs-ease);
		touch-action: manipulation;
	}
	button:hover:not(:disabled) {
		background: var(--fs-action-secondary);
	}
	button:focus-visible {
		outline: none;
		box-shadow: inset var(--fs-focus-ring);
	}
	button:disabled {
		color: var(--fs-text-tertiary);
		cursor: not-allowed;
	}
	@media (pointer: coarse) {
		button {
			width: 2.75rem;
			min-height: 2.75rem;
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.stepper,
		button {
			transition: none;
		}
	}
</style>

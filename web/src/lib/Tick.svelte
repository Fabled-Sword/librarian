<script lang="ts">
	/**
	 * A tick in the corner of a cover: read, on the shelf, the
	 * cover chosen. Five components drew their own, at five sizes and three
	 * paddings.
	 *
	 * `accent` is the reader's own — read, chosen — in the accent with the
	 * action's ink. `quiet` is a fact about the book rather than about them —
	 * on the shelf — on the page's ground in secondary text.
	 *
	 * With a `label` it is said, as real text rather than an aria-label: a bare
	 * <span> carries no role, and a label on a roleless element is not reliably
	 * announced. Without one it is decoration, because the card says it
	 * elsewhere.
	 *
	 * The frame it sits on must be positioned.
	 */
	let {
		tone = 'accent',
		size = 'md',
		corner = 'start',
		label
	}: {
		tone?: 'accent' | 'quiet';
		/** md on a card; sm on a smaller cover; xs on a strip's thumbnail. */
		size?: 'md' | 'sm' | 'xs';
		/** start is top-left; end is bottom-right, clear of a picture's subject. */
		corner?: 'start' | 'end';
		label?: string;
	} = $props();
</script>

<span class="tick {tone} {size} {corner}" title={label} aria-hidden={label ? undefined : 'true'}>
	<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M3 8.5 6.5 12 13 4.5" /></svg>
	{#if label}<span class="fs-sr">{label}</span>{/if}
</span>

<style>
	.tick {
		position: absolute;
		top: var(--fs-space-1);
		left: var(--fs-space-1);
		display: flex;
		padding: 3px;
		border-radius: var(--fs-radius-pill);
	}
	.end {
		top: auto;
		left: auto;
		right: var(--fs-space-1);
		bottom: var(--fs-space-1);
	}
	.accent {
		background: var(--fs-accent);
		color: var(--fs-text-on-action);
	}
	.quiet {
		background: var(--fs-surface-page);
		color: var(--fs-text-secondary);
	}
	svg {
		width: 0.75rem;
		height: 0.75rem;
		fill: none;
		stroke: currentColor;
		stroke-width: 2.5;
		stroke-linecap: round;
		stroke-linejoin: round;
	}
	.md {
		top: var(--fs-space-2);
		left: var(--fs-space-2);
		padding: var(--fs-space-1);
		box-shadow: var(--fs-shadow-1);
	}
	.md svg {
		width: 0.875rem;
		height: 0.875rem;
		stroke-width: 2;
	}
	.xs {
		padding: 2px;
	}
	.xs svg {
		width: 0.625rem;
		height: 0.625rem;
	}
	.quiet svg {
		stroke-width: 2;
	}
</style>

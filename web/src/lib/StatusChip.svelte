<script lang="ts" module>
	/**
	 * The one vocabulary of a state's colour. `neutral` is the default and it
	 * is load-bearing: "not set up" and "no key yet" are STATES, not problems,
	 * and colouring them as warnings makes a correct fresh install look broken.
	 * `busy` is something on its way — full-strength text, set apart from the
	 * settled rows without spending the accent on a status. `accent` is for
	 * what is the reader's to act on (waiting in the Inbox, a full-access
	 * token), which is identity, not alarm.
	 */
	export type Tone = 'ok' | 'warn' | 'error' | 'neutral' | 'busy' | 'accent';
</script>

<script lang="ts">
	// ONE STATUS MARK, used wherever a status is shown. A filter toggle is NOT
	// this: a chip you press lives on its page as a button, so "chip" means one
	// thing.
	import type { Snippet } from 'svelte';

	interface Props {
		tone?: Tone;
		/** A number: tabular figures, so a count that changes does not jitter. */
		count?: boolean;
		title?: string;
		children: Snippet;
	}

	let { tone = 'neutral', count = false, title, children }: Props = $props();
</script>

<span class="chip {tone}" class:count {title}>{@render children()}</span>

<style>
	.chip {
		display: inline-flex;
		align-items: center;
		flex: none;
		padding: 0 var(--fs-space-2);
		border-radius: var(--fs-radius-pill);
		background: var(--fs-surface-hover);
		font-size: var(--fs-size-body-sm);
		line-height: 1.6;
		white-space: nowrap;
		color: var(--fs-text-secondary);
	}
	.ok {
		color: var(--fs-success-fg);
	}
	.warn {
		color: var(--fs-warning);
	}
	.error {
		color: var(--fs-error-fg);
	}
	.busy {
		color: var(--fs-text-primary);
	}
	.accent {
		color: var(--fs-accent);
		background: var(--fs-accent-soft);
	}
	.count {
		font-variant-numeric: tabular-nums;
	}
</style>

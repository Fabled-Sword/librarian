<script lang="ts">
	import { onMount, tick, type Snippet } from 'svelte';

	/**
	 * The second press of a two-step action: a sentence saying exactly
	 * what will happen — and what will not — then the button that does it and
	 * one that backs out.
	 *
	 * Two presses rather than the browser's confirm(): the sandbox the app can
	 * run in answers confirm() as false without showing anything, and the
	 * sentence is the point — "Remove" reads as "delete my audiobooks" to
	 * anyone who has not thought about it.
	 *
	 * The caller owns whether it is open, and draws it in place of (or beside)
	 * the press that opened it.
	 *
	 * THE SAME KEYS EVERYWHERE. On opening, focus goes to the field if there is
	 * one (Maintenance's typed word), otherwise to the way out — never to the
	 * button that acts, so a second Enter cannot do what the first only asked
	 * about. Escape backs out. On closing, focus goes back to whatever opened it
	 * if that is still on the page.
	 */
	let {
		children,
		fields,
		confirm,
		busyLabel,
		cancel = 'Keep it',
		tone = 'destructive',
		busy = false,
		ready = true,
		compact = true,
		onconfirm,
		oncancel
	}: {
		/** The question: what this does, in full. Drawn as one paragraph. */
		children: Snippet;
		/** Anything to settle before confirming — a typed word, a choice. */
		fields?: Snippet;
		confirm: string;
		/** The confirm button's words while the action runs. */
		busyLabel?: string;
		cancel?: string;
		/** `destructive` for what cannot be pressed back; `neutral` for a large
		 *  but ordinary action, like restoring every book from its sidecar. */
		tone?: 'destructive' | 'neutral';
		busy?: boolean;
		/** False holds the confirm button until `fields` are settled. */
		ready?: boolean;
		compact?: boolean;
		onconfirm: () => void;
		oncancel: () => void;
	} = $props();

	let box: HTMLDivElement;
	let back: HTMLButtonElement;

	onMount(() => {
		const opener = document.activeElement;
		void tick().then(() => {
			const field = box.querySelector<HTMLElement>('input, select, textarea');
			(field ?? back).focus();
		});
		return () => {
			if (opener instanceof HTMLElement && opener.isConnected) opener.focus();
		};
	});

	function onkeydown(e: KeyboardEvent) {
		if (e.key === 'Escape' && !busy) {
			e.preventDefault();
			oncancel();
		}
	}
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div class="confirm" role="group" bind:this={box} {onkeydown}>
	<p>{@render children()}</p>
	{@render fields?.()}
	<div class="fs-actions">
		<button
			class="fs-btn"
			class:fs-btn--destructive={tone === 'destructive'}
			class:fs-btn--compact={compact}
			disabled={busy || !ready}
			onclick={onconfirm}
		>
			{busy && busyLabel ? busyLabel : confirm}
		</button>
		<button
			class="fs-btn fs-btn--ghost"
			class:fs-btn--compact={compact}
			disabled={busy}
			bind:this={back}
			onclick={oncancel}
		>
			{cancel}
		</button>
	</div>
</div>

<style>
	.confirm {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-3);
		padding: var(--fs-space-3);
		border-radius: var(--fs-radius-md);
		background: var(--fs-surface-hover);
	}
	p {
		margin: 0;
		font-size: var(--fs-size-body-sm);
		line-height: var(--fs-leading-body);
	}
</style>

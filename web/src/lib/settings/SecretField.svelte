<script lang="ts">
	// A write-only credential on a settings card: an API key or a password that
	// is pasted, saved, and never shown again. Every metadata provider card
	// writes this row the same way — its draft, its busy flag, the same help
	// sentence, the same rule.
	//
	// The page does the writing: `save` and `remove` call the server, reload,
	// say what went wrong on the page's own error line, and resolve true when
	// it went. The row keeps the draft, and clears it only after a save that
	// went — leaving a secret bound means it sits in the DOM for the rest of
	// the session.
	import type { Snippet } from 'svelte';

	let {
		id,
		label,
		noun,
		has,
		placeholder = 'Paste it here',
		save,
		remove,
		children
	}: {
		id: string;
		label: string;
		/** What it is, for the button: "Save key", "Save password". */
		noun: 'key' | 'password';
		/** One is stored, so it can be removed. */
		has: boolean;
		placeholder?: string;
		/** Sent AS TYPED: a password's surrounding space is part of it. */
		save: (raw: string) => Promise<boolean>;
		remove: () => Promise<boolean>;
		/** Help said before the never-shown-again line. */
		children?: Snippet;
	} = $props();

	let draft = $state('');
	let busy = $state(false);

	async function run(write: () => Promise<boolean>, clears: boolean) {
		if (busy) return;
		busy = true;
		try {
			if ((await write()) && clears) draft = '';
		} finally {
			busy = false;
		}
	}
</script>

<div class="secret">
	<div class="fs-field">
		<label for={id}>{label}</label>
		<input
			{id}
			class="fs-input"
			type="password"
			autocomplete="off"
			{placeholder}
			bind:value={draft}
		/>
		{#if children}<span class="muted">{@render children()}</span>{/if}
		<span class="muted">
			Never shown again once saved — not here, not in a log. If you lose one, paste a new one.
		</span>
	</div>
	<div class="fs-actions">
		<!-- "Save key" / "Save password", not "Save": the card already has a
		     Save for its settings. Only the emptiness check trims, so a box
		     holding nothing but spaces is untouched rather than sent and refused. -->
		<button
			class="fs-btn fs-btn--compact"
			disabled={busy || !draft.trim()}
			onclick={() => draft.trim() && run(() => save(draft), true)}
		>
			{busy ? 'Saving…' : `Save ${noun}`}
		</button>
		{#if has}
			<button
				class="fs-btn fs-btn--ghost fs-btn--compact"
				disabled={busy}
				onclick={() => run(remove, false)}>Remove</button
			>
		{/if}
	</div>
</div>

<style>
	.secret {
		display: flex;
		gap: var(--fs-space-4);
		align-items: flex-start;
		flex-wrap: wrap;
		margin-top: var(--fs-space-4);
		padding-top: var(--fs-space-4);
		border-top: var(--fs-border);
	}
	.secret .fs-field {
		flex: 1 1 20rem;
	}
</style>

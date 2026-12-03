<script lang="ts">
	import type { Snippet } from 'svelte';
	import { copyText } from '#lib/clipboard.ts';

	// A SECRET SHOWN ONCE: a fresh invite link, a fresh API token. The server
	// keeps only a hash, so this is the one time it exists in a form anyone
	// can use, and the panel says so in the caller's words. Invites and Tokens
	// each drew one, two different ways; this is the Invites
	// one.
	//
	// The value is always in a selectable field too: on plain HTTP there is no
	// clipboard, and copyText selects the field instead.
	let {
		value,
		label,
		ondone,
		children
	}: {
		value: string;
		/** What the field holds, for a screen reader: "The invite link". */
		label: string;
		ondone: () => void;
		children: Snippet;
	} = $props();

	let copied = $state(false);
	let box: HTMLInputElement | undefined = $state();

	// A new secret has not been copied yet.
	$effect(() => {
		void value;
		copied = false;
	});

	async function copy() {
		copied = await copyText(value, box);
	}
</script>

<div class="fs-card fs-card--featured shown">
	<p>{@render children()}</p>
	<div class="linkrow fs-actions">
		<!-- readonly, not disabled: a disabled input cannot be selected, which
		     defeats the whole fallback. -->
		<input class="fs-input" readonly {value} aria-label={label} bind:this={box} />
		<button class="fs-btn fs-btn--compact" onclick={copy}>
			{copied ? 'Copied' : 'Copy'}
		</button>
		<button class="fs-btn fs-btn--ghost fs-btn--compact" onclick={ondone}>Done</button>
	</div>
</div>

<style>
	.shown p {
		margin: 0 0 var(--fs-space-3);
		font-size: var(--fs-size-body-sm);
		line-height: var(--fs-leading-body);
	}
	.linkrow .fs-input {
		flex: 1 1 20rem;
		font-family: var(--fs-font-mono);
		font-size: var(--fs-size-code);
	}
</style>

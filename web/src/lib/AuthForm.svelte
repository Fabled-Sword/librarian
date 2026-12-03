<!--
	The one page shape for signing in and creating an account: the
	name, and a single form in a card in the middle of an empty page. Login
	and register each wrote this whole frame and its styles; they had already
	drifted (the register hint lost its line height).

	The children are the form's contents. `.lede` and `.hint` are styled here
	for them: the lede is what this form is for, a hint the quiet line under a
	field or at the foot.
-->
<script lang="ts">
	import type { Snippet } from 'svelte';

	let {
		onsubmit,
		children
	}: {
		onsubmit: (event: SubmitEvent) => void;
		children: Snippet;
	} = $props();
</script>

<div class="auth">
	<form class="fs-card" {onsubmit}>
		<h1>Fabled Librarian</h1>
		{@render children()}
	</form>
</div>

<style>
	.auth {
		min-height: 100vh;
		display: grid;
		place-items: center;
		padding: var(--fs-layout-page-pad);
	}
	form {
		width: 100%;
		max-width: var(--fs-layout-form);
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-4);
	}
	h1 {
		font-family: var(--fs-font-display);
		font-size: var(--fs-size-h2);
		font-weight: var(--fs-weight-medium);
		color: var(--fs-accent);
		margin: 0;
	}
	form :global(.lede) {
		margin: 0;
		color: var(--fs-text-secondary);
		font-size: var(--fs-size-body-sm);
		line-height: var(--fs-leading-body);
	}
	form :global(.hint) {
		margin: 0;
		color: var(--fs-text-tertiary);
		font-size: var(--fs-size-body-sm);
		line-height: var(--fs-leading-body);
	}
	form :global(.hint a) {
		color: var(--fs-text-secondary);
	}
</style>

<script module lang="ts">
	// Module-level so every instance gets its own heading id without asking the
	// caller for one.
	let next = 0;
</script>

<script lang="ts">
	import type { Snippet } from 'svelte';

	// The one dialog in the app. The NATIVE <dialog> in modal mode, because it
	// already does the parts a hand-rolled overlay gets wrong: focus moves in
	// and is trapped, Escape closes it, the page behind is inert to both the
	// pointer and a screen reader, and focus returns to the opener on close.
	//
	// WHEN TO USE IT, AND WHEN NOT. A dialog is for a task with a page
	// of its own — one that brings its own content and is finished or given up
	// before you go back: editing a book's details (EditDetails), making a
	// new library (Libraries).
	// Everything else opens IN PLACE, beside the thing it is about, so that
	// thing stays in view while you act on it: flagging a book (FlagBook),
	// joining an author (MergeAuthor), linking an account (HardcoverLink),
	// picking a cover (CoverPicker), and every second press (ConfirmInline).
	// Nothing else in the app draws an overlay.
	let {
		open = $bindable(false),
		title,
		children
	}: { open?: boolean; title: string; children: Snippet } = $props();

	const headingID = `fs-dialog-${++next}`;
	let el: HTMLDialogElement | undefined = $state();

	$effect(() => {
		if (!el) return;
		if (open && !el.open) {
			// jsdom, where the tests run, does not implement the modal top layer.
			// The open attribute is the same element without it, which is all a
			// test needs to find what is inside.
			try {
				el.showModal();
			} catch {
				// Already open non-modally, or not implemented.
			}
			if (!el.open) el.setAttribute('open', '');
		} else if (!open && el.open) {
			try {
				el.close();
			} catch {
				// Not implemented; the attribute below is the same state.
			}
			el.removeAttribute('open');
		}
	});
</script>

<!-- No close on a backdrop click, deliberately: this holds forms, and a stray
     click outside one that throws away half a library is worse than the one
     extra keypress Escape or Cancel costs. -->
<dialog bind:this={el} class="fs-dialog" aria-labelledby={headingID} onclose={() => (open = false)}>
	{#if open}
		<header>
			<h2 id={headingID}>{title}</h2>
			<button
				type="button"
				class="fs-btn fs-btn--ghost fs-btn--compact"
				aria-label="Close"
				onclick={() => (open = false)}>✕</button
			>
		</header>
		{@render children()}
	{/if}
</dialog>

<style>
	.fs-dialog {
		/* CENTRED EXPLICITLY, because Tailwind's preflight un-centres it.
		   A modal <dialog> is centred by the UA stylesheet's
		   `dialog:modal { margin: auto }`, and Tailwind v4's preflight opens
		   with `*, ::before, ::after, ::backdrop { margin: 0 }` — an AUTHOR
		   rule, which outranks the UA's whatever the order. So every modal in
		   this app sat in the top-left corner against its own backdrop, and
		   nothing in this file was wrong to look at. */
		margin: auto;
		width: min(52rem, calc(100vw - 2 * var(--fs-space-4)));
		max-height: calc(100vh - 2 * var(--fs-space-6));
		overflow: auto;
		padding: var(--fs-space-5);
		color: var(--fs-text-primary);
		background: var(--fs-surface-raised);
		border: var(--fs-border);
		border-radius: var(--fs-radius-lg);
		box-shadow: var(--fs-shadow-3);
	}
	.fs-dialog::backdrop {
		background: var(--fs-overlay);
	}
	header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--fs-space-4);
		margin-bottom: var(--fs-space-4);
	}
	h2 {
		font-size: var(--fs-size-h3);
	}
</style>

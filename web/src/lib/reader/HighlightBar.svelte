<script lang="ts">
	import { HIGHLIGHT_COLORS, HIGHLIGHT_FILL, type HighlightColor, type Selected } from './engine';
	import type { Highlight, HighlightChange } from './marks';
	import './reader.css';

	// Below the page while there is something to do with a highlight:
	// text selected — highlight it in a colour, or with a
	// note — or a highlight pressed, to write its note, change its colour,
	// share it with the book's other readers, or take it away. Another
	// reader's shared highlight is shown, not edited.
	let {
		selected,
		editing,
		busy = false,
		onhighlight,
		onsave,
		onremove,
		onclose,
		oncopy
	}: {
		selected: Selected | null;
		editing: Highlight | null;
		busy?: boolean;
		onhighlight: (color: HighlightColor, withNote: boolean) => void;
		onsave: (h: Highlight, change: HighlightChange) => void;
		onremove: (h: Highlight) => void;
		onclose: () => void;
		/** Copies the selection: offered on a touch screen, where the browser's own menu is not. */
		oncopy?: () => void;
	} = $props();

	// The form's own copy of the highlight being edited, taken when it opens.
	let note = $state('');
	let color = $state<HighlightColor>('yellow');
	let shared = $state(false);
	let editingID = '';
	$effect.pre(() => {
		if (editing && editing.id !== editingID) {
			editingID = editing.id;
			note = editing.note ?? '';
			color = editing.color;
			shared = editing.shared;
		}
		if (!editing) editingID = '';
	});
</script>

{#snippet swatches(pick: (c: HighlightColor) => void, chosen?: HighlightColor)}
	<span class="swatches" role="group" aria-label="Colour">
		{#each HIGHLIGHT_COLORS as c (c)}
			<button
				class="swatch"
				style:--swatch={HIGHLIGHT_FILL[c]}
				aria-label={`Highlight in ${c}`}
				aria-pressed={chosen ? chosen === c : undefined}
				disabled={busy}
				onclick={() => pick(c)}
			></button>
		{/each}
	</span>
{/snippet}

{#if editing}
	<section class="bar" aria-label="Highlight">
		{#if editing.excerpt}<blockquote
				class="highlight-quote"
				style:--swatch={HIGHLIGHT_FILL[editing.color]}
			>
				{editing.excerpt}
			</blockquote>{/if}
		{#if editing.mine}
			<label class="fs-sr" for="highlight-note">Your note</label>
			<textarea
				id="highlight-note"
				class="fs-input"
				rows="3"
				placeholder="Your note (optional)"
				bind:value={note}></textarea>
			<div class="row">
				{@render swatches((c) => (color = c), color)}
				<label class="fs-check">
					<input type="checkbox" bind:checked={shared} />
					Share with other readers of this book
				</label>
			</div>
			<div class="row">
				<button
					class="fs-btn fs-btn--compact"
					disabled={busy}
					onclick={() => onsave(editing, { note, color, shared })}>Save</button
				>
				<button
					class="fs-btn fs-btn--ghost fs-btn--compact"
					disabled={busy}
					onclick={() => onremove(editing)}>Remove highlight</button
				>
				<button class="fs-btn fs-btn--ghost fs-btn--compact" onclick={onclose}>Close</button>
			</div>
		{:else}
			{#if editing.note}<p class="note">{editing.note}</p>{/if}
			<div class="row">
				<span class="muted">Shared by {editing.by}</span>
				<button class="fs-btn fs-btn--ghost fs-btn--compact" onclick={onclose}>Close</button>
			</div>
		{/if}
	</section>
{:else if selected}
	<section class="bar" aria-label="Selected text">
		<div class="row">
			{@render swatches((c) => onhighlight(c, false))}
			<button
				class="fs-btn fs-btn--ghost fs-btn--compact"
				disabled={busy}
				onclick={() => onhighlight('yellow', true)}>Highlight with a note</button
			>
			{#if oncopy}
				<button class="fs-btn fs-btn--ghost fs-btn--compact" onclick={oncopy}>Copy</button>
			{/if}
		</div>
	</section>
{/if}

<style>
	.bar {
		display: grid;
		gap: var(--fs-space-2);
		padding: var(--fs-space-2) var(--fs-space-4);
		border-top: 1px solid var(--fs-border-color);
		background: var(--fs-surface-raised);
	}
	.row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--fs-space-3);
	}
	.swatches {
		display: inline-flex;
		gap: var(--fs-space-2);
	}
	.swatch {
		width: 2rem;
		height: 2rem;
		padding: 0;
		border: 2px solid transparent;
		border-radius: var(--fs-radius-pill);
		background: var(--swatch);
		cursor: pointer;
	}
	.swatch[aria-pressed='true'] {
		border-color: var(--fs-text-primary);
	}
	.swatch:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
	blockquote {
		margin: 0;
		color: var(--fs-text-secondary);
		max-height: 4.5em;
		overflow: hidden;
	}
	.note {
		margin: 0;
		white-space: pre-wrap;
	}
	textarea {
		resize: vertical;
	}
</style>

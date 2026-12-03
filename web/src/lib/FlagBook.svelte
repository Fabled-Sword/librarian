<script lang="ts">
	import { api, messageFor } from '#lib/api.ts';
	import type { Book } from '#lib/catalogue.svelte.ts';
	import type { DataFlag } from '#lib/review.svelte.ts';

	/**
	 * "Something here is wrong" — without having to say what is right.
	 *
	 * EditDetails sits next to this and asks the opposite question: it wants the
	 * corrected value. That is the right control when the reader knows the
	 * answer, and no control at all when they are looking at a book whose title
	 * is visibly junk and they have no idea what it should be. Before this, the
	 * honest response to that book was to close the page.
	 */
	// trigger: false when a menu opens it (the book page's, by begin()), and
	// this draws only what follows the press.
	let {
		book,
		onchanged,
		trigger = true
	}: { book: Book; onchanged: () => void; trigger?: boolean } = $props();

	// The whole-record flag is the one this control raises: a per-field flag
	// needs a field picker, and the question this button asks is the broad one.
	const flag = $derived((book.flags ?? []).find((f: DataFlag) => !f.field_name));

	let open = $state(false);
	let note = $state('');
	let busy = $state(false);
	let error = $state('');

	export function begin() {
		open = true;
	}

	async function raise() {
		busy = true;
		error = '';
		try {
			await api.post(`/api/books/${book.id}/flag`, { note: note.trim() });
			open = false;
			note = '';
			onchanged();
		} catch (err) {
			error = messageFor(err, 'Could not flag this book.');
		} finally {
			// In a finally, so a refused request leaves a form you can try again
			// rather than one wedged mid-request.
			busy = false;
		}
	}

	async function clear() {
		busy = true;
		error = '';
		try {
			await api.del(`/api/books/${book.id}/flag`);
			onchanged();
		} catch (err) {
			error = messageFor(err, 'Could not clear the flag.');
		} finally {
			busy = false;
		}
	}
</script>

{#if flag}
	<div class="flagged">
		<p class="says">
			<strong>Marked as wrong</strong>
			{#if flag.raised_by}· by {flag.raised_by}{/if}
		</p>
		{#if flag.note}
			<p class="note fs-aside">{flag.note}</p>
		{/if}
		<button class="fs-btn fs-btn--ghost fs-btn--compact" disabled={busy} onclick={clear}>
			{busy ? 'Clearing…' : 'It is fine now'}
		</button>
	</div>
{:else if open}
	<div class="asking">
		<label class="fs-field" for="flag-note">
			What looks wrong? <span class="muted">(optional)</span>
		</label>
		<textarea
			id="flag-note"
			class="fs-input"
			rows="2"
			bind:value={note}
			placeholder="The title is the series, not the book"></textarea>
		<div class="fs-actions">
			<button class="fs-btn fs-btn--compact" disabled={busy} onclick={raise}>
				{busy ? 'Marking…' : 'Mark it wrong'}
			</button>
			<button
				class="fs-btn fs-btn--ghost fs-btn--compact"
				disabled={busy}
				onclick={() => (open = false)}
			>
				Cancel
			</button>
		</div>
	</div>
{:else if trigger}
	<button class="fs-btn fs-btn--ghost fs-btn--compact" onclick={() => (open = true)}>
		Something here is wrong
	</button>
{/if}

{#if error}
	<p class="fs-form-error" role="alert">{error}</p>
{/if}

<style>
	.flagged,
	.asking {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: var(--fs-space-2);
	}
	.says {
		margin: 0;
	}
	textarea {
		width: 100%;
		max-width: var(--fs-layout-form);
	}
</style>

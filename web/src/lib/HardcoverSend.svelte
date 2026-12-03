<script lang="ts">
	import { api, messageFor } from '#lib/api.ts';
	import { runtime } from '#lib/format.ts';
	import type { HardcoverSync } from '#lib/catalogue.svelte.ts';

	// Whether this book's reading goes to the reader's own Hardcover,
	// and what happened to the last status sent. Shown only to a reader who
	// has linked Hardcover; the page passes nothing otherwise.
	let { bookID, sync }: { bookID: string; sync: HardcoverSync } = $props();

	let current = $state<HardcoverSync | null>(null);
	const shown = $derived(current ?? sync);
	let saving = $state(false);
	let error = $state('');

	async function toggle() {
		saving = true;
		error = '';
		const url = `/api/books/${bookID}/hardcover/skip`;
		try {
			current = shown.skipped
				? await api.del<HardcoverSync>(url)
				: await api.put<HardcoverSync>(url);
		} catch (err) {
			error = messageFor(err, 'Could not save that.');
		} finally {
			saving = false;
		}
	}

	const lastLine = $derived.by(() => {
		switch (shown.last_state) {
			case 'pending':
				return shown.last_result
					? `Not sent yet: ${shown.last_result}`
					: 'Sending your reading to Hardcover…';
			case 'sent':
				return 'Your reading is on Hardcover.';
			case 'unchanged':
				return 'Hardcover already has your reading.';
			case 'failed':
				return `Couldn't send to Hardcover. ${shown.last_result ?? ''}`.trim();
			default:
				return '';
		}
	});

	// The progress last sent, the way a reader would say it. Pages are worked
	// out from how far through they are, so the page says they are approximate.
	const progressLine = $derived.by(() => {
		if (shown.progress_result) return `Progress not sent: ${shown.progress_result}`;
		if (shown.progress_seconds != null) {
			return `Hardcover has you ${runtime(shown.progress_seconds) || '0m'} in.`;
		}
		if (shown.progress_pages != null) {
			return `Hardcover has you on about page ${shown.progress_pages} — worked out from how far through you are.`;
		}
		return '';
	});

	/** Where their own Hardcover has the book, in words. */
	const ON_HARDCOVER: Record<string, string> = {
		want_to_read: 'On your Hardcover as Want to Read.',
		reading: 'On your Hardcover as Currently Reading.',
		read: 'On your Hardcover as Read.',
		paused: 'On your Hardcover as Paused.',
		did_not_finish: 'On your Hardcover as Did Not Finish.'
	};
</script>

<section class="fs-stack fs-stack--1 send" aria-label="Hardcover sending">
	{#if !shown.sending}
		<p class="muted">
			Sending your reading to Hardcover is off. <a href="/account">Turn it on in your account.</a>
		</p>
	{:else}
		<label class="fs-check">
			<input type="checkbox" checked={!shown.skipped} disabled={saving} onchange={toggle} />
			Send my reading of this book to Hardcover
		</label>
		{#if !shown.skipped && lastLine}
			<p class="muted" role="status">{lastLine}</p>
		{/if}
		{#if !shown.skipped && progressLine}
			<p class="muted">{progressLine}</p>
		{/if}
	{/if}
	{#if shown.conflict}
		<!-- Said, never settled: neither side is changed. -->
		<p class="conflict">{shown.conflict}</p>
	{:else if shown.on_hardcover && ON_HARDCOVER[shown.on_hardcover]}
		<p class="muted">{ON_HARDCOVER[shown.on_hardcover]}</p>
	{/if}
	{#if error}
		<p class="fs-form-error" role="alert">{error}</p>
	{/if}
</section>

<style>
	.send p {
		margin: 0;
	}
	.conflict {
		color: var(--fs-warning);
	}
</style>

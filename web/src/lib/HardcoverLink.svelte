<script lang="ts">
	import EmptyState from '#lib/EmptyState.svelte';
	// A book's Hardcover book and edition — what a reader's status and
	// progress will be sent against — or why there is none. A manager of the
	// library can name the right Hardcover book when the resolver could not,
	// and take that back. Nothing here is ever guessed on their behalf.
	import { api, messageFor } from '#lib/api.ts';
	import type { HardcoverHit, HardcoverLink } from '#lib/catalogue.svelte.ts';

	let {
		bookID,
		title,
		link,
		canEdit = false,
		onchange
	}: {
		bookID: string;
		title: string;
		link?: HardcoverLink;
		canEdit?: boolean;
		onchange: () => void | Promise<void>;
	} = $props();

	let choosing = $state(false);
	let query = $state('');
	let hits = $state<HardcoverHit[]>([]);
	let searching = $state(false);
	let busy = $state(false);
	let error = $state('');

	const HOW: Record<string, string> = {
		asin: 'matched by its ASIN',
		isbn: 'matched by its ISBN',
		default: 'Hardcover’s default edition for the book',
		book: 'the book only — no edition in this format',
		person: 'chosen by hand'
	};

	function open() {
		choosing = true;
		query = title;
		void search();
	}

	async function search() {
		const q = query.trim();
		if (!q) return;
		searching = true;
		error = '';
		try {
			const res = await api.get<{ books: HardcoverHit[]; unavailable: string }>(
				`/api/hardcover/search?q=${encodeURIComponent(q)}`
			);
			hits = (res.books ?? []).filter((h) => h.provider === 'hardcover');
			if (res.unavailable) error = res.unavailable;
		} catch (err) {
			error = messageFor(err, 'Could not search Hardcover.');
		} finally {
			searching = false;
		}
	}

	async function pick(hit: HardcoverHit) {
		busy = true;
		error = '';
		try {
			await api.put(`/api/books/${bookID}/hardcover`, { book_id: Number(hit.id) });
			choosing = false;
			await onchange();
		} catch (err) {
			error = messageFor(err, 'Could not save that.');
		} finally {
			busy = false;
		}
	}

	async function forget() {
		busy = true;
		error = '';
		try {
			await api.del(`/api/books/${bookID}/hardcover`);
			await onchange();
		} catch (err) {
			error = messageFor(err, 'Could not undo that.');
		} finally {
			busy = false;
		}
	}
</script>

{#if link}
	<div class="fs-stack fs-stack--2">
		<p class="line">
			<span class="label">Hardcover</span>
			{#if link.state === 'linked' && link.url}
				<a href={link.url} target="_blank" rel="noopener noreferrer">On Hardcover</a>
				<span class="muted">· {HOW[link.how ?? ''] ?? link.how}</span>
			{:else if link.state === 'unchecked'}
				<span class="muted">Not looked up yet — the next lookup will.</span>
			{:else}
				<span class:warn={link.state === 'ambiguous'} class="muted">
					{link.state === 'ambiguous' ? 'Unsure which book.' : 'Not found.'}
					{link.reason}
				</span>
			{/if}
		</p>
		{#if canEdit}
			<p class="acts">
				{#if !choosing}
					<button class="fs-btn fs-btn--ghost fs-btn--compact" disabled={busy} onclick={open}>
						{link.state === 'linked'
							? 'Choose a different Hardcover book'
							: 'Choose the Hardcover book'}
					</button>
				{/if}
				{#if link.how === 'person'}
					<button class="fs-btn fs-btn--ghost fs-btn--compact" disabled={busy} onclick={forget}>
						Undo my choice
					</button>
				{/if}
			</p>
		{/if}
		{#if choosing}
			<form
				class="find"
				onsubmit={(e) => {
					e.preventDefault();
					void search();
				}}
			>
				<input
					class="fs-input"
					aria-label="Search Hardcover"
					bind:value={query}
					placeholder="Title and author"
				/>
				<button class="fs-btn fs-btn--compact" disabled={searching}>
					{searching ? 'Searching…' : 'Search'}
				</button>
				<button
					type="button"
					class="fs-btn fs-btn--ghost fs-btn--compact"
					onclick={() => (choosing = false)}>Cancel</button
				>
			</form>
			{#if hits.length > 0}
				<ul class="hits" aria-label="Hardcover books">
					{#each hits as h (h.id)}
						<li>
							<span class="what">
								<strong>{h.title}</strong>
								{#if h.authors?.length}<span class="muted"> · {h.authors.join(', ')}</span>{/if}
								{#if h.year}<span class="muted"> · {h.year}</span>{/if}
							</span>
							<button class="fs-btn fs-btn--compact" disabled={busy} onclick={() => pick(h)}>
								This one
							</button>
						</li>
					{/each}
				</ul>
			{:else if !searching}
				<EmptyState compact>Nothing on Hardcover matches that.</EmptyState>
			{/if}
		{/if}
		{#if error}<p class="fs-form-error" role="alert">{error}</p>{/if}
	</div>
{/if}

<style>
	.line,
	.acts {
		margin: 0;
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-2);
		align-items: baseline;
	}
	.label {
		font-weight: var(--fs-weight-medium);
	}
	.warn {
		color: var(--fs-warning);
	}
	.find {
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-2);
	}
	.find .fs-input {
		flex: 1 1 14rem;
	}
	.hits {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
	}
	.hits li {
		display: flex;
		justify-content: space-between;
		align-items: center;
		gap: var(--fs-space-2);
	}
	.what {
		min-width: 0;
	}
</style>

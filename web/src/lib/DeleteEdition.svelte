<script lang="ts">
	import { api, messageFor } from '#lib/api.ts';
	import type { Book } from '#lib/catalogue.svelte.ts';
	import ConfirmInline from '#lib/ConfirmInline.svelte';
	import PathText from '#lib/PathText.svelte';
	import {
		copiesBeside,
		deletionOf,
		readersOf,
		type DeletedFile,
		type Deletion
	} from '#lib/deletion.ts';
	import { count, fileSize, runtime } from '#lib/format.ts';

	/**
	 * Delete this edition — its files from disk and the book from the library.
	 * For keeping the better of two copies of one book.
	 *
	 * Two presses, on purpose: the first says exactly what will happen, the
	 * second does it. Drawn only for an admin, because the server refuses anyone
	 * else — it removes files from the library's disk.
	 *
	 * EXACTLY WHICH COPY: the folder, the files, the length and the
	 * reader, read when the question opens. Two copies of one book carry one
	 * title, and the title alone let the wrong one go.
	 */
	// trigger: false when a menu opens it (the book page's, by begin()), and
	// this draws only what follows the press.
	let {
		book,
		ondeleted,
		trigger = true
	}: { book: Book; ondeleted: (said: string) => void; trigger?: boolean } = $props();

	let asking = $state(false);
	let busy = $state(false);
	let error = $state('');
	let goes = $state<Deletion | null>(null);
	let unread = $state(false);

	export function begin() {
		asking = true;
		void readFiles();
	}

	async function readFiles() {
		goes = null;
		unread = false;
		try {
			const res = await api.get<{ items: DeletedFile[] }>(`/api/books/${book.id}/files`);
			goes = deletionOf(book, res.items ?? []);
		} catch {
			unread = true;
		}
	}

	async function remove() {
		busy = true;
		error = '';
		try {
			const res = await api.del<{ said: string }>(`/api/books/${book.id}`);
			ondeleted(res.said);
		} catch (err) {
			error = messageFor(err, 'Could not delete this edition.');
		} finally {
			busy = false;
		}
	}

	const readers = $derived(readersOf(goes?.narrators));
	// Every copy side by side, this one marked: one copy described
	// alone could not be checked against the one meant.
	const copies = $derived(copiesBeside(book));

	// One string, so the separators keep their spaces: Svelte trims the
	// whitespace that opens an {#if} block, which ran "5 MB· 8h 05m" together.
	const measures = $derived.by(() => {
		if (!goes) return '';
		const parts = [count(goes.files, 'file'), fileSize(goes.bytes)];
		if (goes.seconds > 0) parts.push(runtime(goes.seconds));
		if (readers) parts.push(`read by ${readers}`);
		return parts.join(' · ');
	});
</script>

{#if asking}
	<ConfirmInline
		confirm="Delete the files and the book"
		busyLabel="Deleting…"
		{busy}
		onconfirm={remove}
		oncancel={() => (asking = false)}
	>
		This deletes <strong>{book.title}</strong> ({book.format}) from the library and removes its
		files from disk. Files another book also holds stay. Each reader's place, bookmarks and
		highlights are kept and go on the next copy of this book.
		{#snippet fields()}
			{#if goes}
				<ul class="goes">
					<li>
						{#if goes.folder}
							The folder <PathText path={goes.folder} root={goes.root} />
						{:else}
							Files in {count(goes.folders, 'folder')}
						{/if}
					</li>
					<li>{measures}</li>
					{#if goes.anotherStays}
						<li>Your other {book.format} copy of this book stays.</li>
					{:else}
						<li>This is your only {book.format} copy of this book.</li>
					{/if}
				</ul>
				{#if copies.length}
					<p class="goes">Your copies of this book:</p>
					<ul class="goes copies">
						{#each copies as c (c.id)}
							<li class:going={c.goes}>
								<strong>{c.goes ? 'Deleted' : 'Stays'}</strong>
								{c.label}{c.detail ? ` · ${c.detail}` : ''}
							</li>
						{/each}
					</ul>
				{/if}
			{:else if unread}
				<p class="goes">Which files this removes could not be read.</p>
			{:else}
				<p class="goes">Reading which files this removes…</p>
			{/if}
		{/snippet}
	</ConfirmInline>
{:else if trigger}
	<button class="fs-btn fs-btn--ghost fs-btn--compact" onclick={begin}>
		Delete this edition
	</button>
{/if}

{#if error}
	<p class="fs-form-error" role="alert">{error}</p>
{/if}

<style>
	.goes {
		margin: 0;
		padding-left: var(--fs-space-4);
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
	}
	p.goes {
		padding-left: 0;
	}
	.copies .going {
		color: var(--fs-text-primary);
	}
</style>

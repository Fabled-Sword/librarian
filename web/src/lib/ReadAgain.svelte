<script lang="ts">
	import { api, messageFor } from '#lib/api.ts';
	import type { Book, Rematch } from '#lib/catalogue.svelte.ts';
	import ConfirmInline from '#lib/ConfirmInline.svelte';

	/**
	 * Read it again from its own files — for a copy catalogued as
	 * another book: two The Outlaw of Torn audiobooks filed as Rilla of Ingleside, a
	 * The Oakdale Affair filed as The Lost Princess.
	 *
	 * Nothing on disk changes and nobody's place is lost; only what the copy
	 * was told it is goes. Two presses anyway, because it changes a shared
	 * book every reader of the library sees, and the first press says so.
	 * Drawn only for a manager of the book's library; the server refuses
	 * anyone else.
	 */
	// Only what it names and sends: the book page hands it the whole book, a
	// review card the three fields its alert carries.
	// trigger: false when a menu opens it (the book page's, by begin()), and
	// this draws only what follows the press.
	let {
		book,
		onreread,
		trigger = true
	}: {
		book: Pick<Book, 'id' | 'title' | 'format'>;
		onreread: (said: string) => void;
		trigger?: boolean;
	} = $props();

	let asking = $state(false);
	let busy = $state(false);
	let error = $state('');

	/** What happened, in the person's terms. */
	function rereadSaid(r: Rematch): string {
		// Why it did not go straight back: the identifier that tied it
		// to the old record is named, so a reader who knows it can disagree.
		const ids = r.set_aside ?? [];
		const now =
			`It is “${r.title}” now, from its own files.` +
			(ids.length
				? ` ${ids.length === 1 ? 'An identifier' : 'Identifiers'} pointing at the old record (${ids.join(', ')}) ${ids.length === 1 ? 'was' : 'were'} set aside.`
				: '');
		switch (r.outcome) {
			case 'matched':
			case 'joined':
				return `${now} It matched the catalogue's record for that book.`;
			case 'held':
				return `${now} A record was found for it but not taken: ${r.why ?? 'see the book page'}.`;
			default:
				return r.authors_due > 0
					? `${now} Nothing in the catalogue matches it yet; its author will be read again on the next lookup.`
					: `${now} Nothing in the catalogue matches it yet.`;
		}
	}

	export function begin() {
		asking = true;
	}

	async function reread() {
		busy = true;
		error = '';
		try {
			const res = await api.post<Rematch>(`/api/books/${book.id}/reread`);
			asking = false;
			onreread(rereadSaid(res));
		} catch (err) {
			error = messageFor(err, 'Could not read this book again.');
		} finally {
			busy = false;
		}
	}
</script>

{#if asking}
	<ConfirmInline
		confirm="Read it again"
		busyLabel="Reading it again…"
		cancel="Leave it"
		tone="neutral"
		{busy}
		onconfirm={reread}
		oncancel={() => (asking = false)}
	>
		This takes this {book.format} off <strong>{book.title}</strong> and reads it again from its own
		files: its folder's name and the author they give. Nothing on disk changes, and each reader's
		place, bookmarks and highlights stay with it. <strong>{book.title}</strong> itself stays if it is
		a book in its own right.
	</ConfirmInline>
{:else if trigger}
	<button class="fs-btn fs-btn--ghost fs-btn--compact" onclick={() => (asking = true)}>
		This is a different book
	</button>
{/if}

{#if error}
	<p class="fs-form-error" role="alert">{error}</p>
{/if}

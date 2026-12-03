import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// NOT named +page.test.ts — SvelteKit's route walker rejects an unrecognised
// `+`-prefixed file in a route directory, which breaks the BUILD.
vi.mock('$app/state', () => ({ page: { params: { id: 'keep' } } }));

import { session } from '#lib/session.svelte.ts';
import Page from './[id]/+page.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { admin } from '#lib/session.testsupport.ts';

function author(over: Record<string, unknown> = {}) {
	return {
		id: 'keep',
		name: 'Mark Twain',
		sort_name: 'Twain, Mark',
		books: 1,
		...over
	};
}

/**
 * The page's two reads, the SEARCH, and the merge itself — told apart by url,
 * because the search hits the same /authors path as the list does.
 *
 * `detail` is a function rather than a value so the second read can differ from
 * the first: the whole claim of the merge control is that the page comes back
 * CHANGED, and a stub that answered identically either way could not tell a
 * reload from a no-op.
 */
function serve(detail: () => unknown, hits: unknown[], merged?: unknown) {
	return fakeFetch(({ url, method }) => {
		if (method !== 'GET') return json(merged ?? { aliases: ['Samuel L. Clemens'], unrecorded: [] });
		if (url.includes('/books')) return json({ items: [] });
		if (url.includes('q=')) return json({ items: hits });
		return json(detail());
	});
}

function signIn(isAdmin: boolean) {
	session.user = admin({ is_admin: isAdmin });
}

afterEach(() => {
	vi.unstubAllGlobals();
	session.user = null;
});

describe('joining two entries for one author', () => {
	beforeEach(() => signIn(true));

	it('names the other spellings this author already answers to', async () => {
		serve(() => author({ aliases: ['Samuel L. Clemens', 'Alex Baldwin'] }), []);
		render(Page);

		const aka = await screen.findByRole('list', { name: 'Other names this author is found by' });
		expect(aka.textContent).toContain('Samuel L. Clemens');
		expect(aka.textContent).toContain('Alex Baldwin');
	});

	// THE ONE THAT MATTERS. The whole control is a single irreversible write, so
	// what is asserted is the REQUEST: which row is retired, and which name the
	// survivor is left with.
	it('retires the chosen row and sends the name the operator picked', async () => {
		let merged = false;
		const calls = serve(
			() => (merged ? author({ aliases: ['Samuel L. Clemens'] }) : author()),
			[{ id: 'retire', name: 'Samuel L. Clemens', sort_name: 'Clemens, Samuel L.' }]
		);
		render(Page);

		await screen.findByRole('heading', { name: 'Mark Twain' });
		await fireEvent.click(screen.getByRole('button', { name: /Join another author/ }));

		const box = screen.getByLabelText('The other entry for this author');
		await fireEvent.input(box, { target: { value: 'Clemens' } });

		// Debounced, so the hit does not appear on the keystroke.
		const choose = await screen.findByRole('button', { name: 'Choose' }, { timeout: 2000 });
		await fireEvent.click(choose);

		// Searched by name among the authors, retired spellings included.
		const search = calls.find((c) => c.method === 'GET' && c.url.includes('q='));
		expect(search?.url).toBe('/api/authors?q=Clemens');

		// The retired name is stated in the sentence before anything is pressed,
		// because there is no undo to offer afterwards.
		expect(screen.getByText(/will be removed/).textContent).toContain('Samuel L. Clemens');

		merged = true;
		await fireEvent.click(screen.getByRole('button', { name: 'Join them' }));

		await waitFor(() => {
			const post = calls.find((c) => c.method === 'POST');
			expect(post).toBeTruthy();
			expect(post?.url).toContain('/api/authors/keep/merge');
			// The default is THIS page's name, which is what the reader navigated
			// to — and usually the pen name.
			expect(post?.body).toEqual({
				retire: 'retire',
				name: 'Mark Twain'
			});
		});

		// And the page comes back showing the merge happened, rather than leaving
		// the reader to guess whether the button did anything.
		await screen.findByText('Samuel L. Clemens');
	});

	it('can leave the survivor under the other of the two names', async () => {
		const calls = serve(
			() => author(),
			[{ id: 'retire', name: 'Samuel L. Clemens', sort_name: 'Clemens, Samuel L.' }]
		);
		render(Page);

		await screen.findByRole('heading', { name: 'Mark Twain' });
		await fireEvent.click(screen.getByRole('button', { name: /Join another author/ }));
		await fireEvent.input(screen.getByLabelText('The other entry for this author'), {
			target: { value: 'Clemens' }
		});
		await fireEvent.click(await screen.findByRole('button', { name: 'Choose' }, { timeout: 2000 }));

		await fireEvent.click(screen.getByLabelText('Samuel L. Clemens'));
		await fireEvent.click(screen.getByRole('button', { name: 'Join them' }));

		await waitFor(() => {
			const post = calls.find((c) => c.method === 'POST');
			expect((post?.body as { name?: string }).name).toBe('Samuel L. Clemens');
		});
	});

	// NOT AN ERROR AND NOT SILENCE. `person_aliases` is unique on sort_name across
	// everyone, so the retired spelling sometimes cannot be kept — and then the
	// merge lands while the thing that stops it coming back did not. The page has
	// to say that, or a half-held merge is indistinguishable from a whole one.
	it('says when a spelling could not be kept because another author holds it', async () => {
		serve(
			() => author(),
			[{ id: 'retire', name: 'Samuel L. Clemens', sort_name: 'Clemens, Samuel L.' }],
			{ aliases: [], unrecorded: ['Samuel L. Clemens'] }
		);
		render(Page);

		await screen.findByRole('heading', { name: 'Mark Twain' });
		await fireEvent.click(screen.getByRole('button', { name: /Join another author/ }));
		await fireEvent.input(screen.getByLabelText('The other entry for this author'), {
			target: { value: 'Clemens' }
		});
		await fireEvent.click(await screen.findByRole('button', { name: 'Choose' }, { timeout: 2000 }));
		await fireEvent.click(screen.getByRole('button', { name: 'Join them' }));

		const said = await screen.findByRole('status');
		expect(said.textContent).toContain('Samuel L. Clemens');
		expect(said.textContent).toContain('could not be kept');
		// And it is not reported as a failure: the merge happened.
		expect(screen.queryByRole('alert')).toBeNull();
	});

	// A row cannot be merged into itself, and the page says so by not offering
	// it. The server refuses it too, but an option that always errors is a worse
	// way to state a rule than an option that is not there.
	it('never offers this author as the other entry', async () => {
		serve(
			() => author(),
			[
				{ id: 'keep', name: 'Mark Twain', sort_name: 'Twain, Mark' },
				{ id: 'retire', name: 'Samuel L. Clemens', sort_name: 'Clemens, Samuel L.' }
			]
		);
		render(Page);

		await screen.findByRole('heading', { name: 'Mark Twain' });
		await fireEvent.click(screen.getByRole('button', { name: /Join another author/ }));
		await fireEvent.input(screen.getByLabelText('The other entry for this author'), {
			target: { value: 'Grif' }
		});

		const hits = await screen.findByRole(
			'list',
			{ name: 'Authors matching that name' },
			{ timeout: 2000 }
		);
		expect(hits.textContent).toContain('Samuel L. Clemens');
		expect(hits.textContent).not.toContain('Mark Twain');
	});
});

describe('correcting how an author is written', () => {
	beforeEach(() => signIn(true));

	// "Guy De Maupassant" has no provider record to correct him, so the page is
	// the only way. What is asserted is the request, and that the page
	// comes back with the new name.
	it('sends the corrected spelling and shows it', async () => {
		let renamed = false;
		const calls = serve(
			() =>
				renamed ? author({ name: 'Guy de Maupassant' }) : author({ name: 'Guy De Maupassant' }),
			[],
			{ name: 'Guy de Maupassant', unrecorded: [] }
		);
		render(Page);

		await screen.findByRole('heading', { name: 'Guy De Maupassant' });
		await fireEvent.click(screen.getByRole('button', { name: 'Correct the spelling' }));
		const box = screen.getByLabelText("How this author's name is written") as HTMLInputElement;
		expect(box.value).toBe('Guy De Maupassant');
		await fireEvent.input(box, { target: { value: 'Guy de Maupassant' } });
		renamed = true;
		await fireEvent.click(screen.getByRole('button', { name: 'Save the name' }));

		await screen.findByRole('heading', { name: 'Guy de Maupassant' });
		const put = calls.find((c) => c.method === 'PUT');
		expect(put?.url).toContain('/api/authors/keep/name');
		expect(put?.body).toEqual({ name: 'Guy de Maupassant' });
	});
});

describe('a pen name joined automatically', () => {
	beforeEach(() => signIn(true));

	const joined = {
		id: 'fold1',
		name: 'Samuel Langhorne Clemens',
		claimed_by: 'Mark Twain',
		at: '2026-09-29T02:00:00Z'
	};

	it('says why the name was joined and takes it apart on request', async () => {
		let undone = false;
		const calls = serve(
			() =>
				undone ? author() : author({ aliases: ['Samuel Langhorne Clemens'], joined: [joined] }),
			[],
			{ restored: 'p2' }
		);
		render(Page);

		const list = await screen.findByRole('list', {
			name: 'Names joined to this author automatically'
		});
		expect(list.textContent).toContain(
			'Samuel Langhorne Clemens — Hardcover lists it as a pen name of Mark Twain.'
		);

		undone = true;
		await fireEvent.click(
			screen.getByRole('button', { name: 'Make Samuel Langhorne Clemens a separate author' })
		);

		await waitFor(() => {
			const post = calls.find((c) => c.method === 'POST');
			expect(post?.url).toContain('/api/authors/keep/joined/fold1/undo');
		});
		// Reloaded: the page no longer claims the name.
		await waitFor(() =>
			expect(
				screen.queryByRole('list', { name: 'Names joined to this author automatically' })
			).toBeNull()
		);
	});
});

// An author row is shared by every account, and joining, respelling or
// separating it cannot be undone by a reader, so the three corrections are an
// admin's alone: gated on is_admin, not on the manage right the rest of the
// page uses. Each control is looked for both ways, so a renamed button cannot
// pass as a hidden one.
describe("the author's corrections", () => {
	for (const isAdmin of [true, false]) {
		it(`are ${isAdmin ? '' : 'not '}offered to ${isAdmin ? 'an admin' : 'a reader'}`, async () => {
			signIn(isAdmin);
			serve(
				() =>
					author({
						joined: [
							{
								id: 'fold1',
								name: 'Samuel Langhorne Clemens',
								claimed_by: 'Mark Twain',
								at: '2026-09-29T02:00:00Z'
							}
						]
					}),
				[]
			);
			render(Page);

			await screen.findByRole('heading', { name: 'Mark Twain' });
			for (const name of [/Join another author/, 'Correct the spelling', /separate author/]) {
				const offered = screen.queryByRole('button', { name }) !== null;
				expect(offered, String(name)).toBe(isAdmin);
			}
		});
	}
});

import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import People from './People.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// Settings → People: who has an account, and under each person every library
// with what they may do in it, granted from the same list.

afterEach(() => vi.unstubAllGlobals());

const PEOPLE = [
	{ id: 'u1', username: 'admin', display_name: 'Admin', is_admin: true },
	{ id: 'u2', username: 'reader', display_name: 'A. Reader', is_admin: false }
];

describe("a person's libraries", () => {
	it('lists every library with their access, and a tick grants it', async () => {
		let seesBooks = false;
		const calls = fakeFetch((call) => {
			if (call.url === '/api/users') return json({ items: PEOPLE });
			if (call.url === '/api/users/u2/libraries')
				return json({
					items: [
						{ id: 'l1', name: 'Audiobooks', format: 'audiobook', granted: true, can_manage: false },
						{ id: 'l2', name: 'Books', format: 'ebook', granted: seesBooks, can_manage: false }
					]
				});
			if (call.method === 'PUT') seesBooks = true;
			return json(null, 204);
		});
		render(People);

		await fireEvent.click(
			within((await screen.findByText('A. Reader')).closest('li') as HTMLElement).getByRole(
				'button',
				{ name: 'Libraries' }
			)
		);
		const audio = await screen.findByRole('group', { name: "A. Reader's access to Audiobooks" });
		const books = screen.getByRole('group', { name: "A. Reader's access to Books" });
		expect(within(audio).getByRole('checkbox', { name: 'Can see' })).toBeChecked();
		expect(within(books).getByRole('checkbox', { name: 'Can see' })).not.toBeChecked();
		expect(within(books).getByRole('checkbox', { name: 'Can manage' })).toBeDisabled();

		await fireEvent.click(within(books).getByRole('checkbox', { name: 'Can see' }));
		expect(calls.find((c) => c.method === 'PUT')).toMatchObject({
			url: '/api/libraries/l2/access/u2',
			body: { can_manage: false }
		});
		await vi.waitFor(() =>
			expect(within(books).getByRole('checkbox', { name: 'Can manage' })).not.toBeDisabled()
		);
	});

	it('takes access away when Can see is unticked', async () => {
		const calls = fakeFetch((call) => {
			if (call.url === '/api/users') return json({ items: PEOPLE });
			if (call.url === '/api/users/u2/libraries')
				return json({
					items: [
						{ id: 'l1', name: 'Audiobooks', format: 'audiobook', granted: true, can_manage: true }
					]
				});
			return json(null, 204);
		});
		render(People);

		await fireEvent.click(
			within((await screen.findByText('A. Reader')).closest('li') as HTMLElement).getByRole(
				'button',
				{ name: 'Libraries' }
			)
		);
		const audio = await screen.findByRole('group', { name: "A. Reader's access to Audiobooks" });
		expect(within(audio).getByRole('checkbox', { name: 'Can manage' })).toBeChecked();
		await fireEvent.click(within(audio).getByRole('checkbox', { name: 'Can see' }));
		expect(calls.find((c) => c.method === 'DELETE')?.url).toBe('/api/libraries/l1/access/u2');
	});
});

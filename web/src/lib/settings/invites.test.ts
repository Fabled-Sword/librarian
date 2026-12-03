import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import Invites from './Invites.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// An emailed invite links to the server's public address and nowhere else.
// Without one, an invite with an address is made but not sent, and
// the screen says why and what to set — the link is still shown to send by hand.

const LINK = 'http://192.168.1.20:8080/register?invite=TOKEN';

function serve(answer: Record<string, unknown>) {
	return fakeFetch((call) =>
		call.method === 'POST'
			? json({ url: LINK, token: 'TOKEN', ...answer }, 201)
			: json({ items: [] })
	);
}

afterEach(() => vi.unstubAllGlobals());

async function createFor(email: string) {
	render(Invites);
	await fireEvent.input(screen.getByLabelText('Email (optional)'), { target: { value: email } });
	await fireEvent.click(screen.getByRole('button', { name: 'Create invite' }));
}

describe('an invite with an address', () => {
	it('says why it was not emailed, and still shows the link', async () => {
		serve({
			emailed: false,
			not_emailed:
				"Not emailed: set this server's public address under Behind a proxy, so the email can link to it."
		});
		await createFor('sam@example.com');

		expect(await screen.findByText(/Not emailed: set this server's public address/)).toBeTruthy();
		expect((screen.getByLabelText('The invite link') as HTMLInputElement).value).toBe(LINK);
		expect(screen.queryByText('Queued for delivery.')).toBeNull();
	});

	it('says it was queued when it was', async () => {
		serve({ emailed: true, not_emailed: '' });
		await createFor('sam@example.com');

		expect(await screen.findByText('Queued for delivery.')).toBeTruthy();
		expect(screen.queryByText(/Not emailed/)).toBeNull();
	});
});

describe('the libraries an invite grants', () => {
	const LIBRARIES = [
		{ id: 'l1', name: 'Audiobooks', format: 'audiobook' },
		{ id: 'l2', name: 'Books', format: 'ebook' }
	];

	it('sends the libraries ticked, managing where that is ticked too', async () => {
		const calls = fakeFetch((call) =>
			call.method === 'POST'
				? json({ url: LINK, token: 'TOKEN', emailed: false }, 201)
				: call.url.startsWith('/api/libraries')
					? json({ items: LIBRARIES })
					: json({ items: [] })
		);
		render(Invites);

		const audio = await screen.findByRole('group', { name: "The invite's access to Audiobooks" });
		const books = screen.getByRole('group', { name: "The invite's access to Books" });
		await fireEvent.click(within(audio).getByRole('checkbox', { name: 'Can see' }));
		await fireEvent.click(within(books).getByRole('checkbox', { name: 'Can see' }));
		await fireEvent.click(within(books).getByRole('checkbox', { name: 'Can manage' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Create invite' }));

		await screen.findByLabelText('The invite link');
		const sent = calls.find((c) => c.method === 'POST')?.body as { libraries: unknown };
		expect(sent.libraries).toEqual([
			{ id: 'l1', can_manage: false },
			{ id: 'l2', can_manage: true }
		]);
	});

	it('says what each pending invite grants', async () => {
		fakeFetch((call) =>
			call.url.startsWith('/api/libraries')
				? json({ items: LIBRARIES })
				: json({
						items: [
							{
								id: 'i1',
								note: 'For a reader',
								created_at: '2026-01-01T00:00:00Z',
								expires_at: '2099-01-01T00:00:00Z',
								libraries: [
									{ id: 'l1', name: 'Audiobooks', can_manage: false },
									{ id: 'l2', name: 'Books', can_manage: true }
								]
							}
						]
					})
		);
		render(Invites);

		expect(await screen.findByText(/grants Audiobooks, Books \(manages\)/)).toBeTruthy();
	});
});

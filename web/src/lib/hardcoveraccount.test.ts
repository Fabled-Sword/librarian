import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import HardcoverAccount from './HardcoverAccount.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

const unlinked = { linked: false, has_token: false };
const linked = {
	linked: true,
	has_token: true,
	method: 'token',
	hardcover_user_id: 101,
	username: 'alice',
	profile_url: 'https://hardcover.app/@alice',
	state: 'ok'
};

// answer maps "METHOD url" to the response the server gives.
function serve(answer: Record<string, () => Response>) {
	return fakeFetch(({ method, url }) => {
		const f = answer[`${method} ${url}`];
		if (f) return f();
		// The ledger under a linked account has its own tests.
		if (url === '/api/account/hardcover/ledger') return json({ items: [] });
		if (url === '/api/account/hardcover/goals') return json({ goals: [] });
		return json({ error: { message: 'no' } }, 500);
	});
}

afterEach(() => vi.unstubAllGlobals());

describe("a reader's own Hardcover account", () => {
	it('links a pasted token and shows who it belongs to, never the token', async () => {
		const calls = serve({
			'GET /api/account/hardcover': () => json(unlinked),
			'PUT /api/account/hardcover': () => json(linked)
		});
		render(HardcoverAccount);
		const input = await screen.findByLabelText('Your Hardcover API token');
		await fireEvent.input(input, { target: { value: 'hc-secret' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Link' }));

		await waitFor(() => expect(screen.getByRole('link', { name: '@alice' })).toBeInTheDocument());
		const put = calls.find((c) => c.method === 'PUT');
		expect(put?.body).toEqual({ token: 'hc-secret' });
		// Linked and working: the paste box is gone, and the token with it.
		expect(screen.queryByLabelText('Your Hardcover API token')).toBeNull();
		expect(document.body.innerHTML).not.toContain('hc-secret');
	});

	it("says so when Hardcover refuses the token, and doesn't link", async () => {
		serve({
			'GET /api/account/hardcover': () => json(unlinked),
			'PUT /api/account/hardcover': () =>
				json(
					{
						error: {
							code: 'validation_failed',
							message: 'Check the fields.',
							fields: { token: "Hardcover didn't accept this token." }
						}
					},
					422
				)
		});
		render(HardcoverAccount);
		const input = await screen.findByLabelText('Your Hardcover API token');
		await fireEvent.input(input, { target: { value: 'wrong' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Link' }));

		await waitFor(() =>
			expect(screen.getByRole('alert')).toHaveTextContent("Hardcover didn't accept this token.")
		);
		expect(screen.queryByText(/Linked as/)).toBeNull();
	});

	it('asks for a new token when the old one stopped working', async () => {
		serve({
			'GET /api/account/hardcover': () =>
				json({ ...linked, state: 'relink', problem: 'Hardcover no longer accepts this token.' })
		});
		render(HardcoverAccount);
		expect(await screen.findByRole('alert')).toHaveTextContent(
			'Hardcover no longer accepts this token.'
		);
		expect(screen.getByLabelText('Your Hardcover API token')).toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Link again' })).toBeInTheDocument();
	});

	it('turns sending off', async () => {
		const calls = serve({
			'GET /api/account/hardcover': () => json({ ...linked, send_status: true }),
			'PUT /api/account/hardcover/sync': () => json({ ...linked, send_status: false })
		});
		render(HardcoverAccount);
		const box = await screen.findByLabelText(/Send what I start, finish and give up on/);
		expect(box).toBeChecked();
		await fireEvent.click(box);

		await waitFor(() =>
			expect(screen.getByRole('status')).toHaveTextContent('Nothing more will be sent')
		);
		expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ send_status: false });
		expect(screen.getByLabelText(/Send what I start/)).not.toBeChecked();
	});

	it('signs in with a code at hardcover.app/link, and offers pasting only as the alternative', async () => {
		let polls = 0;
		const calls = serve({
			'GET /api/account/hardcover': () => json({ ...unlinked, oauth_available: true }),
			'POST /api/account/hardcover/device': () =>
				json({
					user_code: 'WDJB-MJHT',
					verification_uri: 'https://hardcover.app/link',
					verification_uri_complete: 'https://hardcover.app/link?code=WDJB-MJHT',
					expires_at: new Date(Date.now() + 900_000).toISOString(),
					interval_seconds: 1
				}),
			'POST /api/account/hardcover/device/poll': () =>
				++polls < 2
					? json({ state: 'pending' })
					: json({
							state: 'linked',
							account: { ...linked, method: 'device', oauth_available: true }
						})
		});
		render(HardcoverAccount);
		await fireEvent.click(await screen.findByRole('button', { name: 'Connect with Hardcover' }));
		// The paste box is tucked away behind "Use a personal token instead".
		expect(screen.getByText('Use a personal token instead')).toBeInTheDocument();

		expect(await screen.findByLabelText('Your code')).toHaveTextContent('WDJB-MJHT');
		expect(screen.getByRole('link', { name: 'hardcover.app/link' })).toHaveAttribute(
			'href',
			'https://hardcover.app/link?code=WDJB-MJHT'
		);

		await waitFor(() => expect(screen.getByRole('link', { name: '@alice' })).toBeInTheDocument(), {
			timeout: 5000
		});
		expect(screen.queryByLabelText('Your code')).toBeNull();
		expect(calls.filter((c) => c.url.endsWith('/device/poll')).length).toBe(2);
	});

	it('says so when the sign-in is declined on Hardcover', async () => {
		serve({
			'GET /api/account/hardcover': () => json({ ...unlinked, oauth_available: true }),
			'POST /api/account/hardcover/device': () =>
				json({
					user_code: 'ABCD-EFGH',
					verification_uri: 'https://hardcover.app/link',
					expires_at: new Date(Date.now() + 900_000).toISOString(),
					interval_seconds: 1
				}),
			'POST /api/account/hardcover/device/poll': () => json({ state: 'denied' })
		});
		render(HardcoverAccount);
		await fireEvent.click(await screen.findByRole('button', { name: 'Connect with Hardcover' }));
		await waitFor(
			() =>
				expect(screen.getByRole('alert')).toHaveTextContent(
					'The sign-in was declined on Hardcover.'
				),
			{ timeout: 5000 }
		);
		expect(screen.getByRole('button', { name: 'Connect with Hardcover' })).toBeInTheDocument();
	});

	it('unlinks', async () => {
		const calls = serve({
			'GET /api/account/hardcover': () => json(linked),
			'DELETE /api/account/hardcover': () => json(null, 204)
		});
		render(HardcoverAccount);
		await fireEvent.click(await screen.findByRole('button', { name: 'Unlink' }));

		await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Unlinked.'));
		expect(calls.some((c) => c.method === 'DELETE')).toBe(true);
		expect(screen.getByLabelText('Your Hardcover API token')).toBeInTheDocument();
		expect(screen.queryByText(/Linked as/)).toBeNull();
	});

	// Reading their shelves back: its own switch, and Read now under it.
	it('reads their shelves back only when asked', async () => {
		const calls = serve({
			'GET /api/account/hardcover': () => json({ ...linked, send_status: true }),
			'PUT /api/account/hardcover/sync': () =>
				json({ ...linked, send_status: true, pull_shelves: true, pull_asked: true })
		});
		render(HardcoverAccount);
		const pull = await screen.findByLabelText(/Read my Hardcover shelves/);
		expect(pull).not.toBeChecked();
		expect(screen.queryByRole('button', { name: 'Read now' })).toBeNull();

		await fireEvent.click(pull);
		await waitFor(() => expect(screen.getByText('Reading your shelves…')).toBeInTheDocument());
		expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ pull_shelves: true });
		expect(screen.getByRole('button', { name: 'Read now' })).toBeDisabled();
	});

	// Reviews and the reading goal need two more scopes: a
	// sign-in made before them is asked to connect again, and the goal shows
	// once it may be read.
	it('shows their reading goal, and asks a sign-in without the new scopes to connect again', async () => {
		serve({
			'GET /api/account/hardcover': () =>
				json({
					...linked,
					method: 'oauth',
					oauth_available: true,
					missing_extras: ['write:reviews', 'read:goals']
				}),
			'GET /api/account/hardcover/goals': () =>
				json({
					goals: [
						{
							id: 2,
							goal: 30,
							metric: 'book',
							progress: 13,
							start_date: '2026-01-01',
							end_date: '2026-12-31',
							description: '2026 Reading Goal',
							state: 'active'
						}
					]
				})
		});
		render(HardcoverAccount);
		expect(
			await screen.findByText(/Connect again to let Fabled Librarian send your reviews/)
		).toBeInTheDocument();
		expect(await screen.findByText(/13 of 30 books/)).toBeInTheDocument();
		expect(screen.getByRole('progressbar', { name: '2026 Reading Goal' })).toHaveAttribute(
			'aria-valuenow',
			'13'
		);
	});

	it('says why a goal cannot be shown', async () => {
		serve({
			'GET /api/account/hardcover': () => json(linked),
			'GET /api/account/hardcover/goals': () =>
				json({ goals: [], unavailable: 'Your Hardcover sign-in does not allow reading your goal.' })
		});
		render(HardcoverAccount);
		expect(await screen.findByText(/does not allow reading your goal/)).toBeInTheDocument();
		expect(screen.queryByText('You have no reading goal on Hardcover.')).toBeNull();
	});
});

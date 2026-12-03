import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import AccountPassword from './AccountPassword.svelte';
import AccountSessions from './AccountSessions.svelte';
import { deviceName, whereLine, type SignedIn } from './sessions';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

afterEach(() => vi.unstubAllGlobals());

const signedIn = (over: Partial<SignedIn> = {}): SignedIn => ({
	id: 's1',
	user_agent: 'Mozilla/5.0 (X11; Linux x86_64; rv:131.0) Gecko/20100101 Firefox/131.0',
	created_at: '2026-10-01T10:00:00Z',
	last_seen_at: '2026-10-04T04:00:00Z',
	expires_at: '2026-10-11T04:00:00Z',
	ip: '203.0.113.7',
	last_ip: '203.0.113.7',
	current: true,
	...over
});

describe('naming a session', () => {
	it.each([
		['Mozilla/5.0 (X11; Linux x86_64; rv:131.0) Gecko/20100101 Firefox/131.0', 'Firefox on Linux'],
		[
			'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/129.0 Safari/537.36 Edg/129.0',
			'Edge on Windows'
		],
		[
			'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1',
			'Safari on iOS'
		],
		['okhttp/4.12.0', 'The Android app'],
		['', 'An unknown device']
	])('%s is %s', (ua, want) => {
		expect(deviceName(ua)).toBe(want);
	});

	it('says where it began when it has moved', () => {
		expect(whereLine(signedIn())).toBe('From 203.0.113.7');
		expect(whereLine(signedIn({ last_ip: '198.51.100.4' }))).toBe(
			'From 198.51.100.4, began at 203.0.113.7'
		);
	});
});

describe('where you are signed in', () => {
	it('signs another session out, and never offers to sign out this one', async () => {
		const calls = fakeFetch(({ method }) =>
			method === 'DELETE'
				? json(null, 204)
				: json({
						items: [
							signedIn(),
							signedIn({
								id: 's2',
								current: false,
								user_agent: 'okhttp/4.12.0',
								last_ip: '198.51.100.9',
								ip: '198.51.100.9'
							})
						]
					})
		);
		render(AccountSessions);
		expect(await screen.findByText('This one')).toBeInTheDocument();
		const buttons = await screen.findAllByRole('button', { name: /^Sign out .*, From / });
		expect(buttons).toHaveLength(1);
		await fireEvent.click(buttons[0]);
		await waitFor(() =>
			expect(calls.some((c) => c.method === 'DELETE' && c.url === '/api/sessions/s2')).toBe(true)
		);
		expect(await screen.findByRole('status')).toHaveTextContent('The Android app is signed out.');
	});

	it('offers nothing to sign out when this is the only session', async () => {
		fakeFetch(() => json({ items: [signedIn()] }));
		render(AccountSessions);
		await screen.findByText('This one');
		expect(screen.queryByRole('button', { name: 'Sign out everywhere else' })).toBeNull();
	});
});

describe('changing your password', () => {
	it('says what is wrong with the current one, beside it', async () => {
		fakeFetch(() =>
			json(
				{
					error: {
						code: 'validation_failed',
						message: 'Some fields need attention.',
						fields: { current: 'That is not your current password.' }
					}
				},
				422
			)
		);
		render(AccountPassword);
		await fireEvent.input(screen.getByLabelText('Current password'), { target: { value: 'nope' } });
		await fireEvent.input(screen.getByLabelText('New password'), {
			target: { value: 'a long new phrase' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Change password' }));
		expect(await screen.findByText('That is not your current password.')).toBeInTheDocument();
	});

	it('says how many other sessions it signed out', async () => {
		const calls = fakeFetch(() => json({ ended: 2 }));
		render(AccountPassword);
		await fireEvent.input(screen.getByLabelText('Current password'), {
			target: { value: 'the old phrase here' }
		});
		await fireEvent.input(screen.getByLabelText('New password'), {
			target: { value: 'a long new phrase' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Change password' }));
		expect(await screen.findByRole('status')).toHaveTextContent('2 other sessions signed out');
		expect(calls[0]).toMatchObject({ method: 'PUT', url: '/api/auth/password' });
	});
});

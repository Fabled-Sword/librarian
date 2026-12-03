import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import Tokens from './Tokens.svelte';
import { fakeFetch, json, type Call } from '#lib/fetch.testsupport.ts';

// API tokens: revoking one is two presses (ConfirmInline), because the
// browser's confirm() answers false without showing anything in the sandbox
// the app can run in, and a revoke the reader never saw asked is a revoke
// that never happens.

const TOKEN = {
	id: 't1',
	name: 'Tablet',
	scope: 'read',
	created_at: '2026-09-01T10:00:00Z',
	last_used_at: '2026-09-30T10:00:00Z'
};

function serve(): Call[] {
	let revoked = false;
	return fakeFetch((call) => {
		if (call.method === 'DELETE') {
			revoked = true;
			return json(null, 204);
		}
		return json({
			items: [revoked ? { ...TOKEN, revoked_at: '2026-10-01T10:00:00Z' } : TOKEN]
		});
	});
}

afterEach(() => vi.unstubAllGlobals());

describe('revoking a token', () => {
	it('asks first, in the page, and revokes only on the second press', async () => {
		const calls = serve();
		render(Tokens);

		await fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }));
		expect(screen.getByText(/stops working immediately/)).toBeTruthy();
		expect(calls.some((c) => c.method === 'DELETE')).toBe(false);

		await fireEvent.click(screen.getByRole('button', { name: 'Revoke it' }));
		await waitFor(() =>
			expect(calls.some((c) => c.method === 'DELETE' && c.url.endsWith('/api/tokens/t1'))).toBe(
				true
			)
		);
		expect(await screen.findByText('No active tokens.')).toBeTruthy();
	});

	it('backs out without revoking', async () => {
		const calls = serve();
		render(Tokens);

		await fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }));
		await fireEvent.click(screen.getByRole('button', { name: 'Keep it' }));
		expect(screen.getByRole('button', { name: 'Revoke' })).toBeTruthy();
		expect(calls.some((c) => c.method === 'DELETE')).toBe(false);
	});
});

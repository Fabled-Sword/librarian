import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import ReadingApps from './ReadingApps.svelte';
import { session } from './session.svelte';
import { type Call, fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { reader } from '#lib/session.testsupport.ts';

const kobo = { id: 't1', name: 'KOReader', scope: 'read', created_at: '2026-11-01T00:00:00Z' };
const script = {
	id: 't2',
	name: 'Backup script',
	scope: 'full',
	created_at: '2026-11-01T00:00:00Z'
};
const gone = {
	id: 't3',
	name: 'Old tablet',
	scope: 'read',
	created_at: '2026-10-01T00:00:00Z',
	revoked_at: '2026-10-02T00:00:00Z'
};

let calls: Call[] = [];

beforeEach(() => {
	session.user = reader({ username: 'reader' });
	calls = fakeFetch(({ method }) =>
		method === 'POST'
			? json({ ...kobo, id: 't9', name: 'Moon+ Reader', token: 'flt_secret' }, 201)
			: json({ items: [kobo, script, gone], next_cursor: '' })
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	session.user = null;
});

describe('reading apps on Account', () => {
	it('gives the catalogue address and the username to sign in with', async () => {
		render(ReadingApps);
		expect(screen.getByText(`${window.location.origin}/api/opds`)).toBeTruthy();
		expect(screen.getByText('reader')).toBeTruthy();
	});

	it('lists only the live read-only tokens, as those are what an app can sign in with', async () => {
		render(ReadingApps);
		expect(await screen.findByText('KOReader')).toBeTruthy();
		expect(screen.queryByText('Backup script')).toBeNull();
		expect(screen.queryByText('Old tablet')).toBeNull();
	});

	it('makes a read-only token that never expires, and shows it once', async () => {
		render(ReadingApps);
		await fireEvent.input(screen.getByLabelText('Which app or device'), {
			target: { value: ' Moon+ Reader ' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Make a password' }));
		await waitFor(() => expect(screen.getByLabelText('The password')).toHaveValue('flt_secret'));
		const post = calls.find((c) => c.method === 'POST');
		expect(post?.url).toBe('/api/tokens');
		expect(post!.body).toEqual({ name: 'Moon+ Reader', scope: 'read', expires_in_days: 0 });
	});
});

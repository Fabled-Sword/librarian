import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import AccountLanguages from './AccountLanguages.svelte';
import { session } from './session.svelte';
import { type Call, fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { reader } from '#lib/session.testsupport.ts';

let calls: Call[] = [];

beforeEach(() => {
	session.user = reader({ id: 'u1', languages: ['en'] });
	calls = fakeFetch(({ body }) =>
		json({ languages: (body as { languages?: string[] } | null)?.languages })
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	session.user = null;
});

describe('the languages a person reads', () => {
	it('starts from the account and saves the ticked set in the order ticked', async () => {
		render(AccountLanguages);
		expect(screen.getByLabelText('English')).toBeChecked();
		expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();

		await fireEvent.click(screen.getByLabelText('Spanish'));
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Saved.'));
		const put = calls.find((c) => c.method === 'PUT');
		expect(put?.url).toBe('/api/account/languages');
		expect(put!.body).toEqual({ languages: ['en', 'es'] });
		// The session carries it, so every shelf that reads it agrees at once.
		expect(session.user?.languages).toEqual(['en', 'es']);
	});

	// The server would fold an empty set to English — which would disagree
	// with the empty boxes on screen — so it is refused before it is sent.
	it('refuses to save no language at all', async () => {
		render(AccountLanguages);
		await fireEvent.click(screen.getByLabelText('English'));
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		expect(screen.getByRole('alert')).toHaveTextContent(/Pick at least one language/);
		expect(calls.find((c) => c.method === 'PUT')).toBeUndefined();
	});
});

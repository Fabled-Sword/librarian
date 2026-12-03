import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import SignInBlocks from './SignInBlocks.svelte';
import { blockLine, triedLine, type SignInBlock } from './signinblocks';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

afterEach(() => vi.unstubAllGlobals());

const block = (over: Partial<SignInBlock> = {}): SignInBlock => ({
	address: '203.0.113.7',
	failures: 4,
	usernames: ['alice'],
	unknown_names: 2,
	first_failed_at: '2026-10-04T04:00:00Z',
	last_failed_at: '2026-10-04T04:05:00Z',
	blocked_at: '2026-10-04T04:03:00Z',
	blocked_until: '2026-10-04T05:03:00Z',
	active: true,
	...over
});

describe('what a blocked address tried', () => {
	it('names the accounts and only counts the other names', () => {
		expect(triedLine(block())).toBe('4 wrong passwords for alice and 2 other names');
	});

	it('says how many when no account was named', () => {
		expect(triedLine(block({ usernames: [], unknown_names: 0, failures: 1 }))).toBe(
			'1 wrong password'
		);
	});

	it('says a block that has run out was one', () => {
		expect(blockLine(block())).toMatch(/^Blocked until /);
		expect(blockLine(block({ active: false }))).toMatch(/^Was blocked until /);
	});
});

describe('the blocked addresses in Settings', () => {
	it('shows nothing while nothing has been blocked', async () => {
		const calls = fakeFetch(() => json({ items: [] }));
		const { container } = render(SignInBlocks);
		await waitFor(() => expect(calls).toHaveLength(1));
		expect(container.textContent?.trim()).toBe('');
	});

	it('lets an address back in', async () => {
		const calls = fakeFetch(({ method }) =>
			method === 'DELETE' ? json(null, 204) : json({ items: [block()] })
		);
		render(SignInBlocks);
		const unblock = await screen.findByRole('button', { name: 'Unblock 203.0.113.7' });
		await fireEvent.click(unblock);
		await waitFor(() =>
			expect(
				calls.some((c) => c.method === 'DELETE' && c.url === '/api/sign-in-blocks/203.0.113.7')
			).toBe(true)
		);
	});

	it('offers no Unblock for a block that has run out', async () => {
		fakeFetch(() => json({ items: [block({ active: false })] }));
		render(SignInBlocks);
		await screen.findByText(/Was blocked until/);
		expect(screen.queryByRole('button', { name: /Unblock/ })).toBeNull();
	});
});

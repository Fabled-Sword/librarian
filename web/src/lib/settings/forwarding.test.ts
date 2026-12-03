import { render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import Forwarding from './Forwarding.svelte';
import { forwardingWarning, type Forwarding as Seen } from './forwarding';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

afterEach(() => vi.unstubAllGlobals());

const seen = (over: Partial<Seen> = {}): Seen => ({
	address: '203.0.113.7',
	peer: '10.0.0.2',
	forwarded_for: ['203.0.113.7'],
	hops: 1,
	https: true,
	...over
});

describe('whether the proxy count looks right for this request', () => {
	it('says nothing when the count matches the chain', () => {
		expect(forwardingWarning(seen())).toBe('');
	});

	it('warns that everyone shares the proxy when a proxy is in front and none is trusted', () => {
		expect(forwardingWarning(seen({ hops: 0, address: '10.0.0.2' }))).toContain(
			'everyone signing in will share its address (10.0.0.2)'
		);
	});

	it('warns when fewer proxies passed the request on than the count', () => {
		expect(forwardingWarning(seen({ hops: 2, address: '10.0.0.2' }))).toBe(
			'Only 1 proxy passed this request on, fewer than 2, so it is treated as coming from 10.0.0.2.'
		);
	});

	it('says nothing for a server reached directly with nothing trusted', () => {
		expect(forwardingWarning(seen({ hops: 0, forwarded_for: [], address: '10.0.0.2' }))).toBe('');
	});
});

describe('the check beside the count', () => {
	it('shows the address the server sees, and the chain it read', async () => {
		const calls = fakeFetch(() => json(seen({ forwarded_for: ['198.51.100.1', '203.0.113.7'] })));
		render(Forwarding, { hops: '1' });
		await waitFor(() =>
			expect(screen.getByText('203.0.113.7', { selector: 'strong' })).toBeInTheDocument()
		);
		expect(screen.getByText(/over HTTPS/)).toBeInTheDocument();
		expect(screen.getByText('Forwarded for 198.51.100.1, 203.0.113.7')).toBeInTheDocument();
		expect(calls[0].url).toBe('/api/settings/forwarding');
	});

	it('raises the warning where it can be seen', async () => {
		fakeFetch(() => json(seen({ hops: 0, address: '10.0.0.2' })));
		render(Forwarding, { hops: '0' });
		await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('none is trusted'));
	});
});

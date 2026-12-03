import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import HardcoverLedger from './HardcoverLedger.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

function serve(answer: Record<string, () => Response>) {
	return fakeFetch(({ method, url }) => {
		const f = answer[`${method} ${url}`];
		return f ? f() : json({ error: { message: 'no' } }, 500);
	});
}

afterEach(() => vi.unstubAllGlobals());

const failedSend = {
	id: '12',
	edition_id: 'e1',
	title: 'The Monster Men',
	status: 'read',
	state: 'failed',
	result: 'Hardcover answered HTTP 500',
	attempts: 5,
	queued_at: '2026-10-01T01:00:00Z',
	done_at: '2026-10-01T02:00:00Z',
	retryable: true
};
const sentSend = {
	id: '11',
	edition_id: 'e1',
	title: 'The Monster Men',
	status: 'reading',
	state: 'sent',
	attempts: 1,
	queued_at: '2026-09-30T01:00:00Z',
	done_at: '2026-09-30T01:00:05Z',
	retryable: false
};

// What was sent to a reader's Hardcover.
describe("a reader's Hardcover ledger", () => {
	it("shows each send with Hardcover's words, and sends a failed one again", async () => {
		let retried = false;
		const calls = serve({
			'GET /api/account/hardcover/ledger': () =>
				json(
					retried
						? {
								items: [
									{ ...failedSend, id: '13', state: 'pending', result: '', retryable: false },
									{ ...failedSend, retryable: false },
									sentSend
								],
								failed: 0,
								pending: 1
							}
						: { items: [failedSend, sentSend], failed: 1, pending: 0 }
				),
			'POST /api/account/hardcover/ledger/12/retry': () => {
				retried = true;
				return json(null, 204);
			}
		});
		render(HardcoverLedger);

		expect(await screen.findByText('Hardcover answered HTTP 500')).toBeInTheDocument();
		expect(screen.getByText('Failed')).toBeInTheDocument();
		expect(screen.getByText('Sent')).toBeInTheDocument();
		expect(screen.getByText(/1 failed and can be sent again/)).toBeInTheDocument();
		// One button: the send that went is not offered again.
		const again = screen.getAllByRole('button', { name: 'Send again' });
		expect(again).toHaveLength(1);

		await fireEvent.click(again[0]);
		await waitFor(() => expect(screen.getByText('Waiting')).toBeInTheDocument());
		expect(calls.some((c) => c.method === 'POST' && c.url.endsWith('/ledger/12/retry'))).toBe(true);
		expect(screen.queryByRole('button', { name: 'Send again' })).not.toBeInTheDocument();
	});

	it('lists progress that did not go, apart from the sends', async () => {
		serve({
			'GET /api/account/hardcover/ledger': () =>
				json({
					items: [],
					progress: [
						{
							edition_id: 'e2',
							title: 'The Outlaw of Torn',
							result: 'Hardcover has you further along, so it was not moved back.',
							waiting: false
						}
					]
				})
		});
		render(HardcoverLedger);

		expect(await screen.findByText('Progress not sent')).toBeInTheDocument();
		expect(screen.getByRole('link', { name: 'The Outlaw of Torn' })).toHaveAttribute(
			'href',
			'/books/e2'
		);
		expect(screen.getByText(/further along/)).toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Send again' })).toBeInTheDocument();
		expect(screen.getByText(/Nothing has been sent yet/)).toBeInTheDocument();
	});
});

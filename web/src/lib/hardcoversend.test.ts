import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import HardcoverSend from './HardcoverSend.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

afterEach(() => vi.unstubAllGlobals());

describe("a book's sending to the reader's Hardcover", () => {
	it('says what happened to the last status, and keeps the book off when asked', async () => {
		const calls = fakeFetch(() => json({ sending: true, skipped: true }));
		render(HardcoverSend, {
			bookID: 'b1',
			sync: { sending: true, skipped: false, last_state: 'sent' }
		});
		expect(screen.getByRole('status')).toHaveTextContent('Your reading is on Hardcover.');
		const box = screen.getByLabelText('Send my reading of this book to Hardcover');
		expect(box).toBeChecked();

		await fireEvent.click(box);
		await waitFor(() =>
			expect(screen.getByLabelText('Send my reading of this book to Hardcover')).not.toBeChecked()
		);
		expect(calls).toEqual([{ url: '/api/books/b1/hardcover/skip', method: 'PUT', body: null }]);
		expect(screen.queryByRole('status')).toBeNull();
	});

	it('says why a status is waiting', () => {
		fakeFetch(() => json({}));
		render(HardcoverSend, {
			bookID: 'b1',
			sync: {
				sending: true,
				skipped: false,
				last_state: 'pending',
				last_result: 'Waiting for this book to be matched to a Hardcover book.'
			}
		});
		expect(screen.getByRole('status')).toHaveTextContent(
			'Not sent yet: Waiting for this book to be matched to a Hardcover book.'
		);
	});

	it('says where Hardcover has the reader, and that pages are approximate', () => {
		fakeFetch(() => json({}));
		const { unmount } = render(HardcoverSend, {
			bookID: 'b1',
			sync: {
				sending: true,
				skipped: false,
				last_state: 'sent',
				progress_seconds: 3 * 3600 + 12 * 60
			}
		});
		expect(screen.getByText('Hardcover has you 3h 12m in.')).toBeInTheDocument();
		unmount();

		render(HardcoverSend, {
			bookID: 'b1',
			sync: { sending: true, skipped: false, progress_pages: 168 }
		});
		expect(
			screen.getByText(/about page 168 — worked out from how far through you are/)
		).toBeInTheDocument();
	});

	it('points to the account when the reader has turned sending off', () => {
		fakeFetch(() => json({}));
		render(HardcoverSend, { bookID: 'b1', sync: { sending: false, skipped: false } });
		expect(screen.queryByRole('checkbox')).toBeNull();
		expect(screen.getByRole('link', { name: /Turn it on/ })).toHaveAttribute('href', '/account');
	});

	// Read back from the reader's own Hardcover: where it stands there,
	// and a disagreement said rather than settled — even with sending off.
	it('says where their Hardcover has the book, and when that disagrees', () => {
		fakeFetch(() => json({}));
		const { unmount } = render(HardcoverSend, {
			bookID: 'b1',
			sync: { sending: false, skipped: false, on_hardcover: 'read' }
		});
		expect(screen.getByText('On your Hardcover as Read.')).toBeInTheDocument();
		unmount();

		render(HardcoverSend, {
			bookID: 'b1',
			sync: {
				sending: true,
				skipped: false,
				on_hardcover: 'read',
				conflict: 'Your Hardcover has this as read, and you are partway through it here.'
			}
		});
		expect(screen.getByText(/partway through it here/)).toBeInTheDocument();
		expect(screen.queryByText('On your Hardcover as Read.')).toBeNull();
	});
});

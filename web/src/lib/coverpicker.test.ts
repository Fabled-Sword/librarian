import { render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import CoverPicker from './CoverPicker.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

type Option = {
	url: string;
	id: string;
	source: string;
	current: boolean;
};

function serve(items: Option[], opts: { writeFails?: boolean } = {}) {
	return fakeFetch(({ method }) => {
		if (method === 'GET') return json({ items });
		if (opts.writeFails) {
			return json(
				{ error: { code: 'not_found', message: 'That is not one of this book’s covers.' } },
				404
			);
		}
		return json(null, 204);
	});
}

function option(over: Partial<Option> = {}): Option {
	return { url: '/api/assets/a1', id: 'a1', source: 'cover.jpg', current: true, ...over };
}

afterEach(() => vi.unstubAllGlobals());

describe('CoverPicker', () => {
	// A picker showing one thumbnail beside the picture it is a copy of reads
	// as a bug. Most books have exactly one image, so this is the ORDINARY
	// case, not an edge one.
	it('renders nothing when there is only one image', async () => {
		serve([option()]);
		const { container } = render(CoverPicker, {
			props: { bookID: 'b1', title: 'The Monster Men', onpick: () => {} }
		});
		// Wait for the load to have landed before concluding it drew nothing —
		// otherwise this passes on an empty first frame and would keep passing
		// if the component never rendered at all.
		await waitFor(() => expect(container.querySelector('section')).toBeNull());
		expect(container.querySelectorAll('button')).toHaveLength(0);
	});

	it('offers every image, and marks the one in use', async () => {
		serve([
			option({ id: 'a1', source: 'cover.jpg', current: true }),
			option({ id: 'a2', url: '/api/assets/a2', source: 'back.jpg', current: false })
		]);
		render(CoverPicker, { props: { bookID: 'b1', title: 'The Monster Men', onpick: () => {} } });

		const buttons = await screen.findAllByRole('button');
		expect(buttons).toHaveLength(2);
		// aria-pressed, not a class: which cover is in use has to reach a
		// screen reader, and the accent ring is only visible to an eye.
		expect(buttons[0].getAttribute('aria-pressed')).toBe('true');
		expect(buttons[1].getAttribute('aria-pressed')).toBe('false');
		// The current one is not a button you can press again to no effect.
		expect(buttons[0]).toBeDisabled();
		expect(buttons[1]).not.toBeDisabled();

		// The filename is shown, because two jackets of one book can be
		// indistinguishable at this size and it is the only thing that is not.
		expect(screen.getByText('back.jpg')).toBeTruthy();
	});

	it('sends the asset id, and moves the mark without refetching', async () => {
		const calls = serve([
			option({ id: 'a1', source: 'cover.jpg', current: true }),
			option({ id: 'a2', url: '/api/assets/a2', source: 'back.jpg', current: false })
		]);
		let picked = '';
		render(CoverPicker, {
			props: { bookID: 'b1', title: 'The Monster Men', onpick: (u: string) => (picked = u) }
		});

		const buttons = await screen.findAllByRole('button');
		buttons[1].click();

		await waitFor(() => expect(picked).toBe('/api/assets/a2'));
		const write = calls.find((c) => c.method === 'PUT');
		expect(write?.url).toContain('/api/books/b1/cover');
		expect(write?.body).toEqual({ asset_id: 'a2' });

		// The mark moved from local state. A refetch here would leave the old
		// cover on screen for a whole round trip.
		expect(calls.filter((c) => c.method === 'GET')).toHaveLength(1);
		await waitFor(() => {
			const now = screen.getAllByRole('button');
			expect(now[1].getAttribute('aria-pressed')).toBe('true');
		});
	});

	it('says so when the write is refused, and leaves the mark where it was', async () => {
		serve(
			[
				option({ id: 'a1', source: 'cover.jpg', current: true }),
				option({ id: 'a2', url: '/api/assets/a2', source: 'back.jpg', current: false })
			],
			{ writeFails: true }
		);
		let picked = '';
		render(CoverPicker, {
			props: { bookID: 'b1', title: 'The Monster Men', onpick: (u: string) => (picked = u) }
		});

		const buttons = await screen.findAllByRole('button');
		buttons[1].click();

		await screen.findByRole('alert');
		// The important half: a failed write must not move the mark, or the
		// page claims a cover the server never accepted.
		expect(picked).toBe('');
		const now = screen.getAllByRole('button');
		expect(now[0].getAttribute('aria-pressed')).toBe('true');
	});
});

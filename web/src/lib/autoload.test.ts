import { fireEvent, render, screen } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';

import AutoLoad from './AutoLoad.svelte';
import { liveObservers, scrollToSentinel } from './autoload.testsupport';

// The end of a paged list. Four things have to hold, and three of them are
// about NOT fetching — which is the half a "Show more" button got for free and
// this component has to earn.

describe('AutoLoad', () => {
	it('asks for the next page when the reader reaches the end', async () => {
		const more = vi.fn();
		render(AutoLoad, { props: { hasMore: true, loading: false, more } });

		expect(more, 'fetched before the reader got anywhere near the end').not.toHaveBeenCalled();

		await scrollToSentinel();
		expect(more).toHaveBeenCalled();
	});

	it('watches nothing once the list is finished', async () => {
		const more = vi.fn();
		render(AutoLoad, { props: { hasMore: false, loading: false, more } });

		// No sentinel and no observer left behind — and nothing to press, which
		// is the whole point.
		expect(liveObservers()).toBe(0);
		expect(screen.queryByRole('button')).not.toBeInTheDocument();

		await scrollToSentinel();
		expect(more).not.toHaveBeenCalled();
	});

	// THE LOOP this component exists to prevent. `hasMore` is still true after a
	// page fails, so an observer left armed re-fires on the next scroll and a
	// dead endpoint becomes a request storm.
	it('stops watching after a failure, and offers the press instead', async () => {
		const more = vi.fn();
		render(AutoLoad, {
			props: { hasMore: true, loading: false, error: 'Could not load more books.', more }
		});

		expect(liveObservers(), 'still watching after a failed page').toBe(0);
		await scrollToSentinel();
		expect(more, 'a failed page re-fetched itself from the observer').not.toHaveBeenCalled();

		expect(screen.getByText('Could not load more books.')).toBeInTheDocument();
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		expect(more).toHaveBeenCalledTimes(1);
	});

	it('says a page is on its way, and does not ask for a second one meanwhile', async () => {
		const more = vi.fn();
		render(AutoLoad, {
			props: { hasMore: true, loading: true, more, what: 'more books' }
		});

		expect(screen.getByText(/Loading more books/)).toBeInTheDocument();
		expect(liveObservers(), 'watching while a page is already in flight').toBe(0);

		await scrollToSentinel();
		expect(more).not.toHaveBeenCalled();
	});

	it('tells a screen reader when more arrives', () => {
		render(AutoLoad, { props: { hasMore: true, loading: true, more: vi.fn() } });
		// Polite, not assertive: more of a list is never worth interrupting
		// what is being read.
		const live = screen.getByText(/Loading/).closest('[aria-live]');
		expect(live).toHaveAttribute('aria-live', 'polite');
	});
});

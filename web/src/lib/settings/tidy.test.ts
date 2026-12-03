import { render, screen } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import Tidy from './Tidy.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// What the daily tidy last did. "Not run yet", "ran with nothing to
// do" and "removed this much" have to read differently, or the operator cannot
// tell a quiet tidy from a broken one.
function serve(body: unknown) {
	fakeFetch(() => json(body));
}

afterEach(() => {
	vi.unstubAllGlobals();
});

describe('the tidy line', () => {
	it('says when the first tidy will run, before one has', async () => {
		serve({ at: null, swept: [] });
		render(Tidy);
		expect(
			await screen.findByText(/first tidy runs soon after the server starts/i)
		).toBeInTheDocument();
	});

	it('says a pass found nothing old enough, rather than nothing at all', async () => {
		serve({ at: '2026-10-19T03:00:00Z', swept: [{ what: 'finished scans', rows: 0 }] });
		render(Tidy);
		expect(await screen.findByText(/nothing was old enough to remove/i)).toBeInTheDocument();
	});

	it('names what was removed, and only what was', async () => {
		serve({
			at: '2026-10-19T03:00:00Z',
			swept: [
				{ what: 'copies a search turned down', rows: 2500 },
				{ what: 'finished scans', rows: 0 },
				{ what: 'filing moves', rows: 1 }
			]
		});
		render(Tidy);
		const line = await screen.findByText(/removed 2500 rows of copies a search turned down/i);
		expect(line).toHaveTextContent(/1 row of filing moves/);
		expect(line).not.toHaveTextContent(/finished scans/);
	});

	it('says what could not be tidied, and that the rest was', async () => {
		serve({
			at: '2026-10-19T03:00:00Z',
			swept: [],
			error: 'Could not trim finished scans: deadlock'
		});
		render(Tidy);
		expect(await screen.findByText(/Could not trim finished scans/)).toHaveTextContent(
			/rest was tidied/
		);
	});
});

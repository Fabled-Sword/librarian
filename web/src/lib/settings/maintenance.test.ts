import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import Maintenance from './Maintenance.svelte';
import { type Call, fakeFetch, json } from '#lib/fetch.testsupport.ts';

let calls: Call[] = [];

// The tab reads several things when it mounts: the catalogue checks, the
// tidy settings and the scans. Those GETs are answered empty and kept out of
// `calls`, which holds what the ERASE sent: every assertion in this file is
// about that request. The blocks are tested on their own (integrity.test.ts,
// sidecars.test.ts).
function serve(response: Response) {
	calls = [];
	fakeFetch((call) => {
		if (call.url.includes('/api/maintenance/integrity')) return json({ checks: [] });
		if (call.method === 'GET') return json({ items: [] });
		calls.push(call);
		return response;
	});
}

const REMOVED = { works: 97, editions: 291, media_files: 1842, alerts: 176 };

afterEach(() => {
	vi.unstubAllGlobals();
});

/** Get to the typed-word step. */
async function arm() {
	await fireEvent.click(screen.getByRole('button', { name: /Erase the catalogue/ }));
	return screen.getByLabelText(/Type erase to confirm/i);
}

describe('the maintenance tab', () => {
	// The whole reason this is a tab and not a psql recipe is that the operator
	// can see what it costs before they pay it.
	it('says what is lost and what survives before anything is armed', () => {
		serve(json({}));
		render(Maintenance);
		expect(screen.getByText(/Grouping decisions/i)).toBeInTheDocument();
		expect(screen.getByText(/Reading positions/i)).toBeInTheDocument();
		expect(screen.getByText(/nothing on disk is moved/i)).toBeInTheDocument();
		expect(screen.queryByRole('button', { name: 'Erase and rescan' })).not.toBeInTheDocument();
	});

	it('will not erase on a single click', async () => {
		serve(json({}));
		render(Maintenance);
		await arm();
		expect(screen.getByRole('button', { name: 'Erase and rescan' })).toBeDisabled();
		expect(calls).toEqual([]);
	});

	// A near-miss must not go through. This is the assertion that would catch a
	// `startsWith` or a truthiness check replacing the comparison.
	it('is not satisfied by a word that merely contains the confirmation', async () => {
		serve(json({}));
		render(Maintenance);
		const input = await arm();
		await fireEvent.input(input, { target: { value: 'erased' } });
		expect(screen.getByRole('button', { name: 'Erase and rescan' })).toBeDisabled();
	});

	it('accepts the word with stray case and spacing, which is not the thing being guarded against', async () => {
		serve(json({ removed: REMOVED, started: [{ id: 's1' }] }));
		render(Maintenance);
		const input = await arm();
		await fireEvent.input(input, { target: { value: '  Erase ' } });

		const go = screen.getByRole('button', { name: 'Erase and rescan' });
		expect(go).toBeEnabled();
		await fireEvent.click(go);

		await waitFor(() => expect(calls).toHaveLength(1));
		expect(calls[0].url).toBe('/api/maintenance/reset-catalogue');
		expect(calls[0].body).toEqual({ confirm: 'Erase' });
	});

	it('reports what it removed rather than just saying done', async () => {
		serve(json({ removed: REMOVED, started: [{ id: 's1' }, { id: 's2' }] }));
		render(Maintenance);
		const input = await arm();
		await fireEvent.input(input, { target: { value: 'erase' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Erase and rescan' }));

		const result = await screen.findByRole('status');
		expect(result).toHaveTextContent('291 books');
		expect(result).toHaveTextContent(/1[,\u202f\s]?842 files/);
		expect(result).toHaveTextContent('176 alerts');
		expect(result).toHaveTextContent('2 folders');
	});

	// Capacity can refuse every folder, and the scheduler is what picks them up.
	// Saying "0 folders underway" would read as a failure when nothing failed.
	it('says scanning resumes on its own when nothing started', async () => {
		serve(json({ removed: REMOVED, started: [] }));
		render(Maintenance);
		const input = await arm();
		await fireEvent.input(input, { target: { value: 'erase' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Erase and rescan' }));

		const result = await screen.findByRole('status');
		expect(result).toHaveTextContent(/start again on its own/i);
	});

	// THE REFUSAL THAT MATTERS: a scan is walking, the server declines, and the
	// screen must not claim the catalogue is gone.
	it('reports a refusal instead of pretending it worked', async () => {
		serve(
			json(
				{
					error: { code: 'conflict', message: 'A scan is running. Stop it on the Libraries tab.' }
				},
				409
			)
		);
		render(Maintenance);
		const input = await arm();
		await fireEvent.input(input, { target: { value: 'erase' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Erase and rescan' }));

		const alert = await screen.findByRole('alert');
		expect(alert).toHaveTextContent(/A scan is running/i);
		expect(screen.queryByRole('status')).not.toBeInTheDocument();
	});

	it("puts the server's own rejection of the word beside the field", async () => {
		serve(
			json(
				{
					error: {
						code: 'validation',
						message: 'Some fields need attention.',
						fields: { confirm: 'Type erase to confirm.' }
					}
				},
				422
			)
		);
		render(Maintenance);
		const input = await arm();
		await fireEvent.input(input, { target: { value: 'erase' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Erase and rescan' }));

		await waitFor(() => expect(screen.getByText('Type erase to confirm.')).toBeInTheDocument());
		expect(screen.queryByRole('alert')).not.toBeInTheDocument();
	});
});

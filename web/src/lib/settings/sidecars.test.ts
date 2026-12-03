import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';

import Sidecars from './Sidecars.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// Sidecars in Settings → Maintenance: describing every book on disk, and
// reading those descriptions back after a move.

type Summary = {
	books: number;
	wrote: number;
	unchanged: number;
	skipped: number;
	failed: number;
	refusals?: { edition_id: string; why: string; failed?: boolean }[];
};

/** Answers the describe press with summary, and records each POST. */
function serve(summary: Summary): string[] {
	const posts: string[] = [];
	fakeFetch(({ url, method }) => {
		if (method === 'POST') posts.push(url);
		return json(summary);
	});
	return posts;
}

afterEach(() => vi.unstubAllGlobals());

it('describes every book on disk and reports what it wrote', async () => {
	const posts = serve({ books: 4, wrote: 3, unchanged: 1, skipped: 0, failed: 0 });
	render(Sidecars);

	await fireEvent.click(screen.getByRole('button', { name: 'Describe every book' }));

	await waitFor(() => expect(posts).toContain('/api/sidecars'));
	// WROTE IS THE NUMBER THAT MEANS SOMETHING, and "already correct" beside it is
	// what makes a second press legible rather than looking like a no-op failure.
	const said = await screen.findByRole('status');
	expect(said.textContent).toContain('3 written');
	expect(said.textContent).toContain('1 already correct');
});

// A book that cannot be described is NAMED: "2 not ready" without saying which
// is a report nobody can act on.
it('names the books it could not describe', async () => {
	serve({
		books: 4,
		wrote: 2,
		unchanged: 0,
		skipped: 1,
		failed: 1,
		refusals: [
			{ edition_id: 'e-undecided', why: 'Nothing has decided which files are this book yet.' },
			{ edition_id: 'e-broken', why: 'sidecar: place /lib/x: permission denied', failed: true }
		]
	});
	render(Sidecars);

	await fireEvent.click(screen.getByRole('button', { name: 'Describe every book' }));

	const snags = await screen.findByRole('list', { name: 'Books that were not described' });
	expect(snags.textContent).toContain('Nothing has decided which files are this book yet.');
	expect(snags.textContent).toContain('permission denied');
	// A pass that wrote some and failed others is not an error state: the books it
	// could describe are described.
	expect(screen.queryByRole('alert')).toBeNull();
});

it('checks what the books’ own files would restore, then restores them on a press', async () => {
	const posts: string[] = [];
	const report = (applied: boolean) => ({
		applied,
		sidecars: 3,
		adopted: 1,
		matched: 1,
		refused: 1,
		not_ours: 0,
		books: [
			{ dir: '/lib/Twain/Roughing It', title: 'Roughing It', outcome: 'adopted' },
			{
				dir: '/lib/Wells/The Time Machine',
				title: 'The Time Machine',
				outcome: 'refused',
				why: 'A person has already corrected this book here, so the catalogue’s record is kept.'
			}
		]
	});
	fakeFetch(({ url, method }) => {
		if (method === 'POST') posts.push(url);
		return json(report(method === 'POST'));
	});
	render(Sidecars);

	await fireEvent.click(screen.getByRole('button', { name: 'Check what they would restore' }));
	const said = await screen.findByText(/Would restore/);
	expect(said.textContent).toContain('1 already match');
	expect(said.textContent).toContain('1 left as they are');
	expect(screen.getByText(/would be restored/)).toBeInTheDocument();
	expect(screen.getByText(/already corrected this book here/)).toBeInTheDocument();
	expect(posts).toHaveLength(0);

	await fireEvent.click(screen.getByRole('button', { name: 'Restore 1 book' }));
	await waitFor(() => expect(posts).toEqual(['/api/sidecars/adopt']));
	expect(await screen.findByText(/^\s*Restored/)).toBeInTheDocument();
});

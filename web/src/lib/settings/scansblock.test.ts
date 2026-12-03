import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';

import Scans from './Scans.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// Maintenance's Scans block: one line a library, when it was last read,
// and the press that reads it again.

const HOUR_AGO = new Date(Date.now() - 3600_000).toISOString();

function serve() {
	const posts: string[] = [];
	fakeFetch(({ url, method }) => {
		if (method === 'POST') {
			posts.push(url);
			return json({ items: [] });
		}
		if (url.endsWith('/api/libraries')) {
			return json({
				items: [
					{ id: 'l-audio', name: 'Audiobooks' },
					{ id: 'l-new', name: 'New shelf' }
				]
			});
		}
		return json({
			items: [
				{
					id: 's1',
					root_folder_id: 'r1',
					library_id: 'l-audio',
					state: 'succeeded',
					mode: 'incremental',
					started_at: HOUR_AGO,
					finished_at: HOUR_AGO,
					files_seen: 0,
					directories: 0,
					confirmed: 0,
					needs_review: 0,
					skipped: 0,
					proposals: 0,
					vanished: 0,
					errors: []
				}
			]
		});
	});
	return posts;
}

afterEach(() => vi.unstubAllGlobals());

it('says when each library was last read, and scans one on a press', async () => {
	const posts = serve();
	render(Scans);

	const audio = within((await screen.findByText('Audiobooks')).closest('li')!);
	expect(audio.getByText(/Last read 1 hour ago/)).toBeTruthy();
	const fresh = within(screen.getByText('New shelf').closest('li')!);
	expect(fresh.getByText('Never scanned.')).toBeTruthy();

	await fireEvent.click(audio.getByRole('button', { name: 'Scan now' }));
	await waitFor(() => expect(posts).toEqual(['/api/libraries/l-audio/scan?mode=incremental']));
});

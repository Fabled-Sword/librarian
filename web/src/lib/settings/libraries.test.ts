import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import Libraries from './Libraries.svelte';
import { type Call, fakeFetch, json } from '#lib/fetch.testsupport.ts';

let calls: Call[] = [];

// One stub for four endpoints. The component loads libraries, users, root
// folders and the scan state on mount — the folders and the scans are the
// whole point of these tests, now that a library's storage lives on its own
// row rather than on a tab of its own.
function serve(libraries: unknown[], folders: unknown[], scans: unknown[] = []) {
	calls = fakeFetch(({ url, method }) => {
		if (method !== 'GET') return json({ items: [{ id: 's-new' }] }, 202);
		if (url.includes('/api/root-folders')) return json({ items: folders });
		if (url.includes('/api/users')) return json({ items: [] });
		if (url.includes('/api/scans')) return json({ items: scans });
		return json({ items: libraries });
	});
}

const FOLDER = {
	id: 'r1',
	library_id: 'l1',
	path: '/media/audiobooks',
	enabled: true
};

const AUDIOBOOKS = { id: 'l1', name: 'Audiobooks', format: 'audiobook', can_manage: true };

afterEach(() => {
	vi.unstubAllGlobals();
});

// The create form lives in a dialog behind "New library", so every test that
// creates a library opens it the way a person does.
async function openCreate() {
	await fireEvent.click(await screen.findByRole('button', { name: 'New library' }));
	await waitFor(() => expect(screen.getByLabelText('Name')).toBeInTheDocument());
}

describe('the libraries settings tab', () => {
	// The reported defect: two libraries with no storage looked exactly like
	// two configured ones, so the operator went looking for a setting that was
	// on another tab entirely.
	it('says so when a library has nowhere to read from', async () => {
		serve([AUDIOBOOKS], []);
		render(Libraries);
		await waitFor(() => expect(screen.getByText(/No folder yet/i)).toBeInTheDocument());
	});

	it('shows the folder a library reads from', async () => {
		serve(
			[AUDIOBOOKS],
			[
				{
					id: 'f1',
					path: '/media/audiobooks',
					enabled: true,
					library_id: 'l1'
				}
			]
		);
		render(Libraries);

		await waitFor(() => expect(screen.getByText('/media/audiobooks')).toBeInTheDocument());
		expect(screen.queryByText(/No folder yet/i)).not.toBeInTheDocument();
	});

	// A WALK THAT IS COMING, said out loud.
	//
	// Two roots and one slot: one scan starts and the other waits for the
	// slot. Before the watermark the
	// waiting one was not waiting at all — it had been dropped — and the row
	// looked exactly the same either way. The flag is the server's
	// answer, not a comparison this component makes.
	it('says a folder is waiting for a walk when the server says so', async () => {
		serve([AUDIOBOOKS], [{ ...FOLDER, library_id: 'l1', rescan_queued: true }]);
		render(Libraries);

		await waitFor(() => expect(screen.getByText(/Rescan queued/i)).toBeInTheDocument());
	});

	// The other half, and the one that can fail if the badge is rendered
	// unconditionally: a folder nobody is waiting on must not claim a walk is
	// coming.
	it('says nothing about a rescan when none is queued', async () => {
		serve([AUDIOBOOKS], [{ ...FOLDER, library_id: 'l1' }]);
		render(Libraries);

		await waitFor(() => expect(screen.getByText('/media/audiobooks')).toBeInTheDocument());
		expect(screen.queryByText(/Rescan queued/i)).not.toBeInTheDocument();
	});

	it('sends the folder with the library, as one request', async () => {
		serve([], []);
		render(Libraries);
		await openCreate();

		await fireEvent.input(screen.getByLabelText('Name'), { target: { value: 'Audiobooks' } });
		await fireEvent.input(screen.getByLabelText('Folder'), {
			target: { value: '/media/audiobooks' }
		});
		await fireEvent.click(screen.getByRole('button', { name: /Add library/ }));

		await waitFor(() => {
			const post = calls.find((c) => c.method === 'POST');
			expect(post, 'no POST was made').toBeTruthy();
			// One request, carrying both: two can fail between, leaving a
			// library with no folder. Exactly these fields, because the server
			// refuses a field it does not know.
			expect(post!.body).toEqual({
				name: 'Audiobooks',
				format: 'audiobook',
				path: '/media/audiobooks'
			});
		});
	});
});

// A library's folder, its scan and its state all live on the library: a
// library without a folder reads nothing, and a library almost always has
// exactly one folder, so a scan is asked of the library.
describe('a library owns its folder', () => {
	it('scans the library with one press, without asking which folder', async () => {
		serve([AUDIOBOOKS], [FOLDER]);
		render(Libraries);

		await waitFor(() =>
			expect(screen.getByRole('button', { name: 'Scan for changes' })).toBeInTheDocument()
		);
		await fireEvent.click(screen.getByRole('button', { name: 'Scan for changes' }));

		await waitFor(() =>
			expect(calls.some((c) => c.url.includes('/api/libraries/l1/scan'))).toBe(true)
		);
	});

	// Two buttons rather than a mode toggle: they do very different amounts of
	// work, and a toggle makes the expensive one reachable by accident.
	it('asks for a full rescan explicitly', async () => {
		serve([AUDIOBOOKS], [FOLDER]);
		render(Libraries);

		await waitFor(() =>
			expect(screen.getByRole('button', { name: /Full rescan/i })).toBeInTheDocument()
		);
		await fireEvent.click(screen.getByRole('button', { name: /Full rescan/i }));

		await waitFor(() => expect(calls.some((c) => c.url.includes('mode=full'))).toBe(true));
	});

	// "Scan now" and "Rescan everything" both read as "scan my library", and
	// only a full one re-decides a book already on the shelf.
	//
	// The assertion is on the MODE each label sends, not on the labels: a
	// rename that made them sound alike again would still pass a text check,
	// and what has to hold is that the visible names lead to different work.
	it('sends a different mode for each of the two buttons', async () => {
		serve([AUDIOBOOKS], [FOLDER]);
		render(Libraries);

		await waitFor(() =>
			expect(screen.getByRole('button', { name: 'Scan for changes' })).toBeInTheDocument()
		);
		await fireEvent.click(screen.getByRole('button', { name: 'Scan for changes' }));
		await waitFor(() => expect(calls.some((c) => c.url.includes('mode=incremental'))).toBe(true));

		await fireEvent.click(screen.getByRole('button', { name: /Full rescan/i }));
		await waitFor(() => expect(calls.some((c) => c.url.includes('mode=full'))).toBe(true));

		// And neither label reaches the other's mode — a single button wired to
		// both, or a default that ignored the argument, would pass every check
		// above and none of this one.
		const quick = calls.filter((c) => c.url.includes('mode=incremental'));
		const full = calls.filter((c) => c.url.includes('mode=full'));
		expect(quick).toHaveLength(1);
		expect(full).toHaveLength(1);
	});

	// A busy service queues the press: the row says the walk is coming, with no
	// error anywhere on the page and nothing to press again.
	it('says a scan is queued when another is running, rather than failing', async () => {
		calls = fakeFetch(({ url, method }) => {
			if (method !== 'GET') return json({ items: [], queued: ['r1'] });
			if (url.includes('/api/root-folders')) return json({ items: [FOLDER] });
			if (url.includes('/api/users')) return json({ items: [] });
			if (url.includes('/api/scans')) return json({ items: [] });
			return json({ items: [AUDIOBOOKS] });
		});
		render(Libraries);

		await waitFor(() =>
			expect(screen.getByRole('button', { name: /Full rescan/i })).toBeInTheDocument()
		);
		await fireEvent.click(screen.getByRole('button', { name: /Full rescan/i }));

		await waitFor(() => expect(screen.getByText(/Full rescan queued/)).toBeInTheDocument());
		expect(screen.queryByRole('alert')).not.toBeInTheDocument();
	});

	it('offers no scan at all when there is nothing to scan', async () => {
		serve([AUDIOBOOKS], []);
		render(Libraries);

		await waitFor(() => expect(screen.getByText(/No folder yet/i)).toBeInTheDocument());
		expect(screen.queryByRole('button', { name: 'Scan for changes' })).not.toBeInTheDocument();
	});

	// The fix for the folder-less library is now ON the library, rather than a
	// sentence telling the operator to go to another screen.
	it('adds the missing folder in place', async () => {
		serve([AUDIOBOOKS], []);
		render(Libraries);

		await waitFor(() =>
			expect(screen.getByRole('button', { name: /Add one/i })).toBeInTheDocument()
		);
		await fireEvent.click(screen.getByRole('button', { name: /Add one/i }));

		const input = await screen.findByLabelText('Where these books are');
		await fireEvent.input(input, { target: { value: '/media/audiobooks' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Add folder' }));

		await waitFor(() => {
			const post = calls.find((c) => c.method === 'POST' && c.url.includes('root-folders'));
			expect(post).toBeTruthy();
			expect(post?.body).toMatchObject({
				path: '/media/audiobooks',
				library_id: 'l1'
			});
		});
	});

	it('shows what the last scan found, on the library', async () => {
		serve(
			[AUDIOBOOKS],
			[FOLDER],
			[
				{
					id: 's1',
					root_folder_id: 'r1',
					library_id: 'l1',
					state: 'succeeded',
					mode: 'incremental',
					vanished: 0,
					rederived: 0,
					held_by_human: 0,
					files_seen: 0,
					directories: 10,
					confirmed: 72,
					needs_review: 3,
					skipped: 0,
					proposals: 0,
					errors: [],
					started_at: new Date().toISOString(),
					finished_at: new Date().toISOString()
				}
			]
		);
		render(Libraries);

		await waitFor(() => expect(screen.getByText(/72 books/)).toBeInTheDocument());
		expect(screen.getByText(/3 need review/)).toBeInTheDocument();
		// And which scan produced them, so a quick scan and a full one are told
		// apart after the fact.
		expect(screen.getByText(/Quick scan/)).toBeInTheDocument();
	});
});

// A library is a name, a format and a folder; the first of each format is the
// default. Languages belong to each person's account, not to a library.
describe('naming a library', () => {
	it('renames with the name alone', async () => {
		serve([AUDIOBOOKS], []);
		render(Libraries);
		await waitFor(() => expect(screen.getByRole('button', { name: 'Rename' })).toBeInTheDocument());
		await fireEvent.click(screen.getByRole('button', { name: 'Rename' }));
		await fireEvent.input(screen.getByLabelText('Library name'), {
			target: { value: 'Audiolibros' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Save' }));

		await waitFor(() => {
			const patch = calls.find((c) => c.method === 'PATCH');
			expect(patch, 'no PATCH was made').toBeTruthy();
			expect(patch!.body).toEqual({ name: 'Audiolibros' });
		});
	});

	// Falsifier: "tag every library" passes a one-library fixture.
	it('marks only the default library of a format', async () => {
		serve(
			[
				{ ...AUDIOBOOKS, is_default: true },
				{ ...AUDIOBOOKS, id: 'lib-2', name: 'Radio dramas', is_default: false }
			],
			[]
		);
		render(Libraries);
		await waitFor(() => expect(screen.getByText('Radio dramas')).toBeInTheDocument());
		expect(screen.getAllByText('Default')).toHaveLength(1);
	});

	describe('the new library dialog', () => {
		// The reported shape: the create form was the largest thing on the tab
		// and the first thing on it, pushing the libraries themselves down.
		it('keeps the form out of the way until New library is pressed', async () => {
			serve([AUDIOBOOKS], [FOLDER]);
			render(Libraries);
			await screen.findByRole('button', { name: 'New library' });
			expect(screen.queryByLabelText('Name')).not.toBeInTheDocument();
			expect(screen.queryByRole('button', { name: /Add library/ })).not.toBeInTheDocument();

			await openCreate();
			expect(screen.getByRole('dialog', { name: 'New library' })).toBeInTheDocument();
		});

		it('closes once the library is created', async () => {
			serve([], []);
			render(Libraries);
			await openCreate();
			await fireEvent.input(screen.getByLabelText('Name'), { target: { value: 'Audiobooks' } });
			await fireEvent.input(screen.getByLabelText('Folder'), {
				target: { value: '/media/audiobooks' }
			});
			await fireEvent.click(screen.getByRole('button', { name: /Add library/ }));

			await waitFor(() => expect(screen.queryByLabelText('Name')).not.toBeInTheDocument());
		});

		// Falsifier: "close whenever the button is pressed" passes the test
		// above. A create the server refuses must leave the form, and the
		// reason, in front of the person who typed it.
		it('stays open, with the reason inside it, when the create fails', async () => {
			calls = fakeFetch(({ method }) =>
				method === 'POST' ? json({ error: 'the folder is not readable' }, 500) : json({ items: [] })
			);
			render(Libraries);
			await openCreate();
			await fireEvent.input(screen.getByLabelText('Name'), { target: { value: 'Audiobooks' } });
			await fireEvent.input(screen.getByLabelText('Folder'), { target: { value: '/nope' } });
			await fireEvent.click(screen.getByRole('button', { name: /Add library/ }));

			const dialog = screen.getByRole('dialog', { name: 'New library' });
			await waitFor(() => expect(dialog.querySelector('[role="alert"]')).not.toBeNull());
			expect(screen.getByLabelText('Name')).toHaveValue('Audiobooks');
		});
	});
});

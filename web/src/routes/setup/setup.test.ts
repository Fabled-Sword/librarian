import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// NOT named +page.test.ts — SvelteKit's route walker rejects an unrecognised
// `+`-prefixed file in a route directory, which breaks the BUILD rather than
// failing a test.

vi.mock('$app/state', () => import('#lib/nav.testsupport.ts'));
vi.mock('$app/navigation', () => import('#lib/nav.testsupport.ts'));

import { session } from '#lib/session.svelte.ts';
import Page from './+page.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { admin, reader } from '#lib/session.testsupport.ts';
import { nav } from '#lib/nav.testsupport.ts';

// The settings the closing page shows as chosen for the operator.
const setting = (key: string, label: string, kind: string, value: string) => ({
	key,
	label,
	help: '',
	kind,
	value,
	default: value,
	secret: false,
	is_default: true,
	has_value: true
});
const SETTINGS = [
	setting('scan.interval', 'Scan every', 'duration', '24h0m0s'),
	setting('network.serve_mbps', 'Send to listeners at most (Mbit/s)', 'float', '5')
];

beforeEach(() => {
	nav.at('http://librarian.test/setup');
	session.user = admin({ languages: ['en'] });
	// Each step is a Settings component that loads its own data on mount.
	fakeFetch(({ url }) => {
		if (url.includes('/api/settings')) return json({ items: SETTINGS });
		if (url.includes('/api/email/status')) return json({ configured: false });
		return json({ items: [] });
	});
});

afterEach(() => {
	vi.unstubAllGlobals();
	session.user = null;
});

const press = (name: string | RegExp) => fireEvent.click(screen.getByRole('button', { name }));

// A step-by-step setup after the first admin registers.
describe('setting up a new server', () => {
	it('opens on the languages step, and Next walks on, keeping the place in the address', async () => {
		render(Page);
		expect(screen.getByText(/Step 1 of 5/)).toBeInTheDocument();
		expect(screen.getByText(/Languages you read/)).toBeInTheDocument();
		// Your languages are not optional: no Skip, and no Back on the first step.
		expect(screen.queryByRole('button', { name: 'Skip' })).not.toBeInTheDocument();
		expect(screen.queryByRole('button', { name: 'Back' })).not.toBeInTheDocument();

		await press('Next');
		expect(screen.getByText(/Step 2 of 5/)).toBeInTheDocument();
		await waitFor(() =>
			expect(screen.getByRole('heading', { name: 'Libraries' })).toBeInTheDocument()
		);
		const last = nav.goto.mock.calls.at(-1)?.[0] as URL;
		expect(last.searchParams.get('step')).toBe('libraries');

		await press('Back');
		expect(screen.getByText(/Step 1 of 5/)).toBeInTheDocument();
	});

	it('opens on the step the address names, and an optional step can be skipped', async () => {
		nav.url = new URL('http://librarian.test/setup?step=email');
		render(Page);
		expect(screen.getByText(/Step 4 of 5/)).toBeInTheDocument();
		expect(screen.getByText(/\(optional\)/)).toBeInTheDocument();
		await waitFor(() => expect(screen.getByRole('heading', { name: 'Email' })).toBeInTheDocument());

		await press('Skip');
		expect(screen.getByText(/Step 5 of 5/)).toBeInTheDocument();
		await waitFor(() =>
			expect(screen.getByRole('heading', { name: 'Invites' })).toBeInTheDocument()
		);
	});

	it('ends on what was chosen for the operator, each with its own control, and the way to the library', async () => {
		nav.url = new URL('http://librarian.test/setup?step=people');
		render(Page);
		await press('Next');

		await waitFor(() =>
			expect(screen.getByRole('heading', { name: 'Chosen for you' })).toBeInTheDocument()
		);
		expect(screen.getByText('Scan every')).toBeInTheDocument();
		expect(screen.getByText('Send to listeners at most (Mbit/s)')).toBeInTheDocument();
		expect(screen.getByRole('link', { name: 'Go to your library' })).toHaveAttribute('href', '/');
		expect(screen.queryByRole('button', { name: 'Next' })).not.toBeInTheDocument();
	});

	// Lookups are made with the server's own key, not the app registration
	// or a reader's linked account, so the step that introduces Hardcover
	// has to ask for it — with the very control Settings → Metadata draws.
	it("asks for the server's Hardcover key on the Hardcover step, and shows it saved", async () => {
		nav.url = new URL('http://librarian.test/setup?step=hardcover');
		let has = false;
		const calls = fakeFetch(({ url, method }) => {
			if (url.endsWith('/api/providers/hardcover/api-key') && method === 'PUT') {
				has = true;
				return json(null, 204);
			}
			if (url.endsWith('/api/providers')) {
				return json({ items: [{ code: 'hardcover', label: 'Hardcover', has_api_key: has }] });
			}
			if (url.includes('/api/settings')) return json({ items: SETTINGS });
			return json({ items: [] });
		});
		render(Page);

		const field = await screen.findByLabelText('API key');
		expect(screen.queryByText('Key saved')).not.toBeInTheDocument();
		await fireEvent.input(field, { target: { value: '  example-token  ' } });
		await press('Save key');

		await waitFor(() => expect(screen.getByText('Key saved')).toBeInTheDocument());
		const put = calls.find((c) => c.method === 'PUT');
		expect(put?.url).toBe('/api/providers/hardcover/api-key');
		expect(put?.body).toEqual({ api_key: 'example-token' });
		expect(screen.getByLabelText('Replace the API key')).toBeInTheDocument();
	});

	it('an address naming no step opens on the first', () => {
		nav.url = new URL('http://librarian.test/setup?step=nonsense');
		render(Page);
		expect(screen.getByText(/Step 1 of 5/)).toBeInTheDocument();
	});

	it('tells a reader it needs an administrator, and draws no step', () => {
		session.user = reader();
		render(Page);
		expect(screen.getByText(/needs an administrator account/)).toBeInTheDocument();
		expect(screen.queryByRole('button', { name: 'Next' })).not.toBeInTheDocument();
	});
});

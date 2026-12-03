import { render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';

// Not a module-scope stub: vi.mock is hoisted above the imports, so the
// reactive page comes in through the factory's own import.
vi.mock('$app/state', async () => await import('#lib/page.testsupport.svelte.ts'));

import { page } from '#lib/page.testsupport.svelte.ts';
import Page from './[id]/+page.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

const BOOKS: Record<string, unknown> = {
	b1: { id: 'b1', library_id: 'l1', title: 'A Princess of Mars', format: 'ebook' },
	b2: { id: 'b2', library_id: 'l1', title: 'The Gods of Mars', format: 'ebook' }
};

afterEach(() => vi.unstubAllGlobals());

it('shows the next book when a link within the page moves to it', async () => {
	fakeFetch(({ url }) => {
		const id = /\/api\/books\/([^/?]+)$/.exec(url)?.[1] ?? '';
		return json(BOOKS[id] ?? { items: [] });
	});
	page.params = { id: 'b1' };
	render(Page);
	await waitFor(() =>
		expect(screen.getByRole('heading', { name: 'A Princess of Mars' })).toBeInTheDocument()
	);

	page.params = { id: 'b2' };

	await waitFor(() =>
		expect(screen.getByRole('heading', { name: 'The Gods of Mars' })).toBeInTheDocument()
	);
	expect(screen.queryByRole('heading', { name: 'A Princess of Mars' })).not.toBeInTheDocument();
});

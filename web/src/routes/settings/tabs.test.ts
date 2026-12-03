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
import { admin } from '#lib/session.testsupport.ts';
import { nav } from '#lib/nav.testsupport.ts';

// Every panel loads something on mount, and the assertions below are on
// headings. An empty page satisfies all of them but the catalogue checks and
// the Log's count, which answer in their own shape. Each request gets a
// Response of its own: a body reads once, and a shared one leaves every panel
// after the first drawing its error.
function serve(logged: number) {
	fakeFetch(({ url }) => {
		if (url.includes('/api/maintenance/integrity')) return json({ checks: [] });
		if (url.includes('/api/log')) return json({ items: [], counts: { filing: logged } });
		return json({ items: [] });
	});
}

beforeEach(() => {
	nav.at('http://librarian.test/settings');
	session.user = admin();
	serve(2);
});

afterEach(() => {
	vi.unstubAllGlobals();
	session.user = null;
});

const panel = (name: string | RegExp) => screen.getByRole('heading', { level: 2, name });

// The rail: five sections, each everything about one thing.
describe('the settings rail', () => {
	it('opens Libraries by default, and lists it first', async () => {
		render(Page);
		await waitFor(() => expect(panel('Libraries')).toBeInTheDocument());
		await waitFor(() => expect(screen.getByRole('tab', { name: 'Log' })).toBeInTheDocument());
		const tabs = screen.getAllByRole('tab').map((b) => b.textContent?.trim());
		expect(tabs).toEqual(['Libraries', 'People', 'Metadata', 'Maintenance', 'Log']);
	});

	// The Log lists books earlier versions moved, and nothing is added to it
	// any more: its section appears only while it has something in it.
	it('leaves the Log out when it is empty', async () => {
		serve(0);
		render(Page);
		await waitFor(() => expect(panel('Libraries')).toBeInTheDocument());
		await new Promise((r) => setTimeout(r, 0));
		const tabs = screen.getAllByRole('tab').map((b) => b.textContent?.trim());
		expect(tabs).toEqual(['Libraries', 'People', 'Metadata', 'Maintenance']);
	});

	// The tab is not derived from page.url, which a shallow navigation does
	// not update: derived, clicking a tab would move the address bar and leave
	// the panel showing Libraries.
	it('shows the section that was clicked', async () => {
		render(Page);
		await waitFor(() => expect(panel('Libraries')).toBeInTheDocument());

		await fireEvent.click(screen.getByRole('tab', { name: 'People' }));

		await waitFor(() => expect(panel('Invites')).toBeInTheDocument());
		expect(screen.queryByRole('heading', { level: 2, name: 'Libraries' })).not.toBeInTheDocument();
	});

	it('holds everything about one thing in its section', async () => {
		render(Page);
		await waitFor(() => expect(screen.getByRole('tab', { name: 'Log' })).toBeInTheDocument());
		for (const [section, headings] of [
			['People', ['People', 'Invites', 'API tokens', 'Email']],
			['Metadata', ['Metadata']],
			['Maintenance', ['Maintenance']],
			['Log', ['Log']],
			['Libraries', ['Libraries']]
		] as const) {
			await fireEvent.click(screen.getByRole('tab', { name: section }));
			for (const h of headings) await waitFor(() => expect(panel(h)).toBeInTheDocument());
		}
	});

	it('opens the section named in the URL, so a section can be linked to', async () => {
		nav.url = new URL('http://librarian.test/settings?tab=maintenance');
		render(Page);
		await waitFor(() => expect(panel('Maintenance')).toBeInTheDocument());
	});

	it('falls back to Libraries when the URL names a section that does not exist', async () => {
		// "general" was a tab until the rail; an old link lands somewhere real.
		nav.url = new URL('http://librarian.test/settings?tab=general');
		render(Page);
		await waitFor(() => expect(panel('Libraries')).toBeInTheDocument());
	});

	it('writes the section to the URL so it stays linkable', async () => {
		render(Page);
		await fireEvent.click(screen.getByRole('tab', { name: 'People' }));

		await waitFor(() => expect(nav.goto).toHaveBeenCalled());
		const written = new URL(String(nav.goto.mock.calls.at(-1)?.[0]));
		expect(written.searchParams.get('tab')).toBe('people');
	});

	it('marks the open section for assistive tech, not just visually', async () => {
		render(Page);
		await fireEvent.click(screen.getByRole('tab', { name: 'People' }));

		await waitFor(() =>
			expect(screen.getByRole('tab', { name: 'People' })).toHaveAttribute('aria-selected', 'true')
		);
		expect(screen.getByRole('tab', { name: 'Libraries' })).toHaveAttribute(
			'aria-selected',
			'false'
		);
	});
});

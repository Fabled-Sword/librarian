import { fireEvent, render, screen } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

// The one tab row: the same keys on every page, and the chosen tab in
// the address on the pages that ask for it.

vi.mock('$app/state', () => import('#lib/nav.testsupport.ts'));
vi.mock('$app/navigation', () => import('#lib/nav.testsupport.ts'));

import Tabs, { tabFromURL } from './Tabs.svelte';
import { nav } from '#lib/nav.testsupport.ts';

const TABS = [
	{ id: 'one', label: 'One' },
	{ id: 'two', label: 'Two', count: 3 },
	{ id: 'three', label: 'Three' }
] as const;

beforeEach(() => nav.at('http://librarian.test/somewhere?keep=1'));

function draw(props: { inURL?: boolean; vertical?: boolean } = {}) {
	const onSelect = vi.fn();
	render(Tabs, { tabs: [...TABS], active: 'two', label: 'Which', onSelect, ...props });
	return onSelect;
}

const tab = (name: string) => screen.getByRole('tab', { name: new RegExp(`^${name}`) });

describe('Tabs', () => {
	it('is reached once by Tab, on the chosen tab', () => {
		draw();
		expect(tab('Two').tabIndex).toBe(0);
		expect(tab('One').tabIndex).toBe(-1);
		expect(tab('Three').tabIndex).toBe(-1);
		expect(tab('Two')).toHaveAttribute('aria-selected', 'true');
	});

	it('moves along the row with the arrows, Home and End, choosing nothing', async () => {
		const onSelect = draw();
		tab('Two').focus();

		await fireEvent.keyDown(tab('Two'), { key: 'ArrowRight' });
		expect(document.activeElement).toBe(tab('Three'));
		await fireEvent.keyDown(tab('Three'), { key: 'ArrowRight' });
		expect(document.activeElement).toBe(tab('One'));
		await fireEvent.keyDown(tab('One'), { key: 'ArrowLeft' });
		expect(document.activeElement).toBe(tab('Three'));
		await fireEvent.keyDown(tab('Three'), { key: 'Home' });
		expect(document.activeElement).toBe(tab('One'));
		await fireEvent.keyDown(tab('One'), { key: 'End' });
		expect(document.activeElement).toBe(tab('Three'));

		// Moving is not choosing: a Settings panel loads as it opens.
		expect(onSelect).not.toHaveBeenCalled();
	});

	it('chooses on a press, and leaves the address alone unless asked', async () => {
		const onSelect = draw();
		await fireEvent.click(tab('Three'));
		expect(onSelect).toHaveBeenCalledWith('three');
		expect(nav.goto).not.toHaveBeenCalled();
	});

	it('writes the chosen tab to the address, keeping the rest of it', async () => {
		draw({ inURL: true });
		await fireEvent.click(tab('One'));
		const [url, opts] = nav.goto.mock.calls.at(-1) ?? [];
		const written = new URL(String(url));
		expect(written.searchParams.get('tab')).toBe('one');
		expect(written.searchParams.get('keep')).toBe('1');
		// Shallow and replacing: no page load, and no back-button entry per tab.
		expect(opts).toEqual({ shallow: true, replace: true });
	});

	it('reads back only a tab the page draws', () => {
		const ids = TABS.map((t) => t.id);
		expect(tabFromURL(new URL('http://x/p?tab=two'), ids)).toBe('two');
		expect(tabFromURL(new URL('http://x/p?tab=nonsense'), ids)).toBeNull();
		expect(tabFromURL(new URL('http://x/p'), ids)).toBeNull();
	});

	// The rail: Settings' sections down the side.
	it('as a rail, moves with Up and Down and says it is vertical', async () => {
		const onSelect = draw({ vertical: true });
		expect(screen.getByRole('tablist')).toHaveAttribute('aria-orientation', 'vertical');
		tab('Two').focus();
		await fireEvent.keyDown(tab('Two'), { key: 'ArrowDown' });
		expect(document.activeElement).toBe(tab('Three'));
		await fireEvent.keyDown(tab('Three'), { key: 'ArrowUp' });
		expect(document.activeElement).toBe(tab('Two'));
		// Left and Right are not how a column is walked.
		await fireEvent.keyDown(tab('Two'), { key: 'ArrowRight' });
		expect(document.activeElement).toBe(tab('Two'));
		expect(onSelect).not.toHaveBeenCalled();
	});

	it('as a rail, is also a picker for a screen with no side to put it on', async () => {
		const onSelect = draw({ vertical: true, inURL: true });
		const picker = screen.getByRole('combobox', { name: 'Which' }) as HTMLSelectElement;
		expect(picker.value).toBe('two');
		expect([...picker.options].map((o) => o.text)).toEqual(['One', 'Two (3)', 'Three']);
		await fireEvent.change(picker, { target: { value: 'three' } });
		expect(onSelect).toHaveBeenCalledWith('three');
		const written = new URL(String(nav.goto.mock.calls.at(-1)?.[0]));
		expect(written.searchParams.get('tab')).toBe('three');
	});

	it('is no picker as a row', () => {
		draw();
		expect(screen.queryByRole('combobox')).not.toBeInTheDocument();
	});

	it('with an address on every tab, is a nav of links, the chosen one the current page', () => {
		render(Tabs, {
			tabs: [
				{ id: 'books', label: 'Books', href: '/library/books' },
				{ id: 'authors', label: 'Authors', href: '/library/authors', count: 4 }
			],
			active: 'authors',
			label: 'Browse'
		});
		expect(screen.queryByRole('tablist')).not.toBeInTheDocument();
		const nav = screen.getByRole('navigation', { name: 'Browse' });
		const books = screen.getByRole('link', { name: 'Books' });
		const authors = screen.getByRole('link', { name: /^Authors/ });
		expect(nav).toContainElement(books);
		expect(books).toHaveAttribute('href', '/library/books');
		expect(books).not.toHaveAttribute('aria-current');
		expect(authors).toHaveAttribute('aria-current', 'page');
		expect(authors).toHaveTextContent(/Authors\s*4/);
	});
});

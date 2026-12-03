import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('$app/state', () => import('#lib/nav.testsupport.ts'));
vi.mock('$app/navigation', () => import('#lib/nav.testsupport.ts'));

import { badge } from '#lib/review.svelte.ts';
import { session } from '#lib/session.svelte.ts';
import Shell from './Shell.svelte';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';
import { admin, reader } from '#lib/session.testsupport.ts';
import { nav } from '#lib/nav.testsupport.ts';

const ADMIN = admin();
const READER = reader();

// The badges refresh themselves on mount and answer zero; a count a test sets
// has to come after that, or the refresh lands on top of it.
const settle = () => new Promise((r) => setTimeout(r, 20));

const page = createRawSnippet(() => ({ render: () => '<p>page</p>' }));

beforeEach(() => {
	// jsdom has no ResizeObserver, and the header publishes its height with one.
	vi.stubGlobal(
		'ResizeObserver',
		class {
			observe() {}
			disconnect() {}
		}
	);
	// Every badge's refresh answers "nothing waiting" unless a test sets one.
	fakeFetch(() =>
		json({
			items: [],
			total: 0,
			groupings: [],
			pairs: [],
			alerts: [],
			flags: [],
			totals: { all: 0 }
		})
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	session.user = null;
	badge.count = 0;
});

function navLabels(): string[] {
	const nav = screen.getByRole('navigation');
	return within(nav)
		.getAllByRole('link')
		.map((a) => (a.firstChild?.textContent ?? '').trim());
}

describe('the nav', () => {
	it('is four places for an administrator, and Account is not one of them', () => {
		session.user = ADMIN;
		render(Shell, { children: page });
		expect(navLabels()).toEqual(['Home', 'Library', 'Inbox', 'Settings']);
	});

	// The Inbox appears for a reader only when something is actually waiting
	// for them there.
	it('shows a reader the Inbox only when something waits in it', async () => {
		session.user = READER;
		render(Shell, { children: page });
		await settle();
		expect(navLabels()).toEqual(['Home', 'Library']);
		badge.count = 2;
		await waitFor(() => expect(navLabels()).toEqual(['Home', 'Library', 'Inbox']));
	});

	it('counts what waits for review on the Inbox', async () => {
		session.user = ADMIN;
		render(Shell, { children: page });
		await settle();
		badge.count = 2;
		const inbox = within(screen.getByRole('navigation')).getByRole('link', { name: /Inbox/ });
		await waitFor(() => expect(inbox).toHaveTextContent(/^Inbox\s*2$/));
	});
});

describe('the username menu', () => {
	it('opens on the name, holds the account and sign out, and closes on Escape', async () => {
		session.user = ADMIN;
		render(Shell, { children: page });
		const button = screen.getByRole('button', { name: /Alex/ });
		expect(button).toHaveAttribute('aria-expanded', 'false');
		expect(screen.queryByRole('menu')).not.toBeInTheDocument();

		await fireEvent.click(button);
		const menu = screen.getByRole('menu');
		const items = within(menu).getAllByRole('menuitem');
		expect(items.map((i) => i.textContent?.trim())).toEqual(['Account', 'Sign out']);
		expect(items[0]).toHaveAttribute('href', '/account');
		await waitFor(() => expect(items[0]).toHaveFocus());

		await fireEvent.keyDown(menu, { key: 'ArrowDown' });
		expect(items[1]).toHaveFocus();
		await fireEvent.keyDown(menu, { key: 'Home' });
		expect(items[0]).toHaveFocus();
		await fireEvent.keyDown(menu, { key: 'End' });
		expect(items[1]).toHaveFocus();

		await fireEvent.keyDown(menu, { key: 'Escape' });
		expect(screen.queryByRole('menu')).not.toBeInTheDocument();
		expect(button).toHaveFocus();
	});

	// A phone has to be able to find its way to the app.
	it('leads with the Android app when this server offers one, and leaves it out when not', async () => {
		session.user = ADMIN;
		fakeFetch((call) =>
			call.url.includes('/api/client/version')
				? json({ version: '2026.10.04.1200', channel: 'dev', apk_url: '/api/client/apk' })
				: json({ items: [], total: 0, totals: { all: 0 } })
		);
		const { unmount } = render(Shell, { children: page });
		await settle();
		await fireEvent.click(screen.getByRole('button', { name: /Alex/ }));
		const first = within(screen.getByRole('menu')).getAllByRole('menuitem')[0];
		expect(first).toHaveTextContent('Get the Android app');
		expect(first).toHaveAttribute('href', '/account#android-app');
		unmount();

		fakeFetch(() =>
			json({ error: { code: 'no_client_apk', message: 'No Android app here.' } }, 404)
		);
		render(Shell, { children: page });
		await settle();
		await fireEvent.click(screen.getByRole('button', { name: /Alex/ }));
		expect(
			within(screen.getByRole('menu')).queryByRole('menuitem', { name: 'Get the Android app' })
		).not.toBeInTheDocument();
	});

	it('closes on a click outside it', async () => {
		session.user = ADMIN;
		render(Shell, { children: page });
		await fireEvent.click(screen.getByRole('button', { name: /Alex/ }));
		expect(screen.getByRole('menu')).toBeInTheDocument();
		await fireEvent.pointerDown(screen.getByText('page'));
		await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument());
	});

	it('signs out and goes to the login page', async () => {
		session.user = ADMIN;
		const logout = vi.spyOn(session, 'logout').mockResolvedValue();
		render(Shell, { children: page });
		await fireEvent.click(screen.getByRole('button', { name: /Alex/ }));
		await fireEvent.click(screen.getByRole('menuitem', { name: 'Sign out' }));
		await waitFor(() => expect(nav.goto).toHaveBeenCalledWith('/login'));
		expect(logout).toHaveBeenCalled();
	});
});

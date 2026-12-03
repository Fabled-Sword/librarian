import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { session } from '#lib/session.svelte.ts';
import Login from './login/+page.svelte';
import Register from './register/+page.svelte';
import { nav } from '#lib/nav.testsupport.ts';

nav.at('http://localhost/login');

// Signing in and creating an account are one page shape: the name, and
// one form in a card. Named auth.test.ts, not +page.test.ts, for the reason
// books/detail.test.ts gives.

vi.mock('$app/state', () => import('#lib/nav.testsupport.ts'));
vi.mock('$app/navigation', () => import('#lib/nav.testsupport.ts'));

afterEach(() => {
	vi.restoreAllMocks();
	session.setupOpen = false;
	nav.at('http://localhost/login');
});

describe('the sign-in and account pages', () => {
	it('signs in with a name, a password and a box to stay signed in', () => {
		render(Login);
		expect(screen.getByRole('heading', { name: 'Fabled Librarian' })).toBeInTheDocument();
		expect(screen.getByLabelText('Username')).toBeInTheDocument();
		expect(screen.getByLabelText('Password')).toBeInTheDocument();
		expect(
			screen.getByRole('checkbox', { name: 'Stay signed in on this device' })
		).toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Sign in' })).toBeInTheDocument();
	});

	it('lands home, signed in, when the page it was returning to does not exist', async () => {
		nav.url = new URL('http://localhost/login?returnTo=%2Fno-such-page');
		vi.spyOn(session, 'login').mockResolvedValue();
		nav.goto.mockRejectedValueOnce(new Error('Not found'));
		render(Login);
		await fireEvent.input(screen.getByLabelText('Username'), { target: { value: 'reader' } });
		await fireEvent.input(screen.getByLabelText('Password'), { target: { value: 'secret' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
		await waitFor(() => expect(nav.goto).toHaveBeenLastCalledWith('/'));
		expect(nav.goto).toHaveBeenNthCalledWith(1, '/no-such-page');
		expect(screen.queryByText(/Could not sign in/)).not.toBeInTheDocument();
	});

	it('creates the administrator instead while setup is open', () => {
		session.setupOpen = true;
		render(Login);
		expect(screen.getByText(/No accounts exist yet/)).toBeInTheDocument();
		expect(screen.queryByRole('checkbox')).not.toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Create administrator' })).toBeInTheDocument();
	});

	it('says plainly that an account needs an invite, and does not offer the form without one', () => {
		nav.url = new URL('http://localhost/register');
		render(Register);
		expect(screen.getByRole('heading', { name: 'Fabled Librarian' })).toBeInTheDocument();
		expect(screen.getByRole('alert')).toHaveTextContent(/no invite on it/);
		expect(screen.getByLabelText('Username')).toBeDisabled();
		expect(screen.getByRole('button', { name: 'Create account' })).toBeDisabled();
	});

	it('opens the form when the link carries an invite', () => {
		nav.url = new URL('http://localhost/register?invite=abc');
		render(Register);
		expect(screen.getByText(/You have been invited/)).toBeInTheDocument();
		expect(screen.getByLabelText('Username')).toBeEnabled();
	});
});

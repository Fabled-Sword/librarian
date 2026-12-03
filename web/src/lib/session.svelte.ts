// Who is signed in, as one reactive object the whole app reads.
//
// `.svelte.ts` because it uses runes — a plain `.ts` compiles but the $state
// never becomes reactive, and the symptom is a UI that simply does not update
// with no error anywhere.
//
// One instance, exported below. A store per component would mean two components
// disagreeing about whether anyone is signed in.

import { api, ApiError, type SetupStatus, type User } from './api';
import { player } from './player.svelte';

class Session {
	/** The signed-in user, or null. */
	user = $state<User | null>(null);

	/**
	 * False until the first /me call has come back.
	 *
	 * The layout guard MUST wait for this. Without it, every reload flashes the
	 * login screen for a frame before /me resolves — "not loaded yet" and "not
	 * signed in" are both `user === null`, and only this flag tells them apart.
	 */
	loaded = $state(false);

	/**
	 * Whether this account may JOIN TWO AUTHOR ENTRIES INTO ONE.
	 *
	 * is_admin, not manages_any: a merge deletes a catalogue row that every
	 * account shares, and there is no undo — so it is gated the way the server
	 * gates it, on the one right that means "this instance is yours".
	 */
	get mayMergePeople(): boolean {
		return this.user?.is_admin === true;
	}

	/**
	 * Whether this account may DELETE AN EDITION. Admin, like the
	 * server's route: it removes files from the library's disk.
	 */
	get mayDeleteEditions(): boolean {
		return this.user?.is_admin === true;
	}

	/** True while the service will accept the first account with no invite. */
	setupOpen = $state(false);
	setupClosesAt = $state<string | null>(null);

	/**
	 * Resolve the current user and the setup window.
	 *
	 * Both, in one call, because the login screen cannot decide what to render
	 * without knowing whether this is a fresh instance — and asking in two
	 * places would let it render a sign-in form and then swap it.
	 */
	async refresh(): Promise<void> {
		// The setup probe is allowed to fail without taking the session with
		// it: on a configured instance it is merely decorative.
		try {
			const status = await api.get<SetupStatus>('/api/auth/setup');
			this.setupOpen = status.open;
			this.setupClosesAt = status.closes_at;
		} catch {
			this.setupOpen = false;
			this.setupClosesAt = null;
		}

		try {
			this.user = await api.get<User>('/api/auth/me');
		} catch (err) {
			// A 401 is the ordinary answer for "nobody is signed in" and is not
			// an error worth surfacing. Anything else — a network failure, a
			// 500 — leaves the user null too, but the caller sees the throw and
			// can say so rather than silently showing a login form because the
			// database is down.
			this.user = null;
			if (!(err instanceof ApiError) || err.status !== 401) {
				this.loaded = true;
				throw err;
			}
		}
		this.loaded = true;
	}

	async login(username: string, password: string, remember: boolean): Promise<void> {
		const res = await api.post<{ user: User }>('/api/auth/login', {
			username,
			password,
			remember
		});
		this.user = res.user;
		// Signing in closes the setup window as far as this client is
		// concerned: a user now exists.
		this.setupOpen = false;
	}

	async register(input: {
		username: string;
		display_name: string;
		password: string;
		invite: string;
	}): Promise<void> {
		const res = await api.post<{ user: User }>('/api/auth/register', input);
		this.user = res.user;
		this.setupOpen = false;
	}

	async logout(): Promise<void> {
		// The player is put away first, while the session can still save where
		// the reader stopped. It belongs to the app rather than the page, so
		// left alone it would play on after sign-out, and save its place into
		// whoever signs in next on this tab.
		player.close();
		try {
			await api.post<void>('/api/auth/logout');
		} finally {
			// Cleared even if the call failed. A logout that leaves the UI
			// showing a signed-in user because the network blipped is worse
			// than one that clears optimistically — the cookie is gone or it
			// is not, and the server is the authority either way.
			this.user = null;
		}
	}
}

export const session = new Session();

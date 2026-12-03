import { afterEach, describe, expect, it, vi } from 'vitest';

import { api, ApiError, NetworkError, messageFor } from './api';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

/**
 * The error a call rejected with, as the class it is meant to be.
 *
 * `.catch((e) => e)` hands back `unknown`, correctly — a promise can reject
 * with anything — so reading `err.status` off it is something the typechecker
 * cannot allow, and did not, once it was turned on.
 *
 * A helper rather than a cast at each site, because a cast would assert the
 * class without checking it: a call that rejected with the WRONG error, or did
 * not reject at all, would sail past `toBeInstanceOf` into an assertion on
 * `undefined` and fail somewhere unhelpful. Here the check and the narrowing
 * are one statement, and both failures say plainly what happened.
 */
async function rejection<T>(call: Promise<unknown>, want: new (...args: never[]) => T): Promise<T> {
	try {
		await call;
	} catch (e) {
		if (e instanceof want) return e;
		throw new Error(`rejected with ${e}, want a ${want.name}`);
	}
	throw new Error(`resolved, want a rejected ${want.name}`);
}

afterEach(() => {
	vi.unstubAllGlobals();
});

describe('the API client', () => {
	it('returns the parsed body on success', async () => {
		fakeFetch(() => json({ username: 'alex' }));
		await expect(api.get<{ username: string }>('/api/auth/me')).resolves.toEqual({
			username: 'alex'
		});
	});

	it('returns undefined for a 204 rather than trying to parse an empty body', async () => {
		// Logout answers 204. Parsing that as JSON throws, and the symptom is a
		// sign-out that appears to fail while having actually worked.
		fakeFetch(() => json(null, 204));
		await expect(api.post('/api/auth/logout')).resolves.toBeUndefined();
	});

	it('unpacks the error envelope into an ApiError', async () => {
		fakeFetch(() =>
			json(
				{
					error: {
						code: 'invalid_credentials',
						message: 'That username and password do not match.'
					},
					request_id: 'req-123'
				},
				401
			)
		);

		const err = await rejection(api.post('/api/auth/login', {}), ApiError);
		expect(err.status).toBe(401);
		expect(err.code).toBe('invalid_credentials');
		// The request id is what ties a screenshot of an error to a log line.
		expect(err.requestId).toBe('req-123');
	});

	it('carries per-field problems from a 422', async () => {
		fakeFetch(() =>
			json(
				{
					error: {
						code: 'validation_failed',
						message: 'Some fields need attention.',
						fields: { username: 'That username is already taken.' }
					}
				},
				422
			)
		);

		const err = await rejection(api.post('/api/auth/register', {}), ApiError);
		expect(err.fields.username).toBe('That username is already taken.');
	});

	it('survives an error body that is not an envelope', async () => {
		// A reverse proxy returning its own HTML error page is a real thing
		// that happens. Parsing must not be the thing that throws, or the
		// failure reported is a JSON syntax error rather than the 502.
		fakeFetch(() => new Response('<html>502 Bad Gateway</html>', { status: 502 }));

		const err = await rejection(api.get('/api/libraries'), ApiError);
		expect(err.status).toBe(502);
		expect(err.message).toContain('502');
	});

	it('turns a failed fetch into a NetworkError, not an ApiError', async () => {
		// THE distinction this module exists for. "Wrong password" is something
		// a person can fix by typing; "nothing answered" is not, and telling
		// them their password is wrong sends them to reset one that was fine.
		fakeFetch(() => Promise.reject(new TypeError('Failed to fetch')));

		const err = await api.post('/api/auth/login', {}).catch((e) => e);
		expect(err).toBeInstanceOf(NetworkError);
		expect(err).not.toBeInstanceOf(ApiError);
	});

	it('sends a deadline with every request', async () => {
		// Fetch waits forever by default, which presents as a button
		// that spins until the tab is closed.
		//
		// A bare stub, not fakeFetch: what is under test is the RequestInit the
		// client hands to fetch, which a recorded Call does not carry.
		const spy = vi.fn().mockResolvedValue(json({}));
		vi.stubGlobal('fetch', spy);

		await api.get('/api/auth/setup');
		expect(spy.mock.calls[0][1].signal).toBeInstanceOf(AbortSignal);
	});
});

describe('messageFor', () => {
	it('says the server is unreachable for a NetworkError', () => {
		expect(messageFor(new NetworkError())).toMatch(/reach the server/i);
	});

	it('passes an ApiError message through, because the server wrote it for a person', () => {
		const err = new ApiError(
			401,
			'invalid_credentials',
			'That username and password do not match.'
		);
		expect(messageFor(err)).toBe('That username and password do not match.');
	});

	it('falls back for anything else', () => {
		expect(messageFor(new Error('boom'), 'Could not sign in.')).toBe('Could not sign in.');
	});
});

// The web tests' server: a JSON answer, and the record of what was asked.
// What a test's server SAYS stays in the test; how it is stood up is this
// file. copies.test.ts fails on a test that stands up its own.

import { vi } from 'vitest';

/** One request a test's stubbed fetch received. */
export type Call = { url: string; method: string; body: unknown };

/**
 * What a test's server says to one request. `init` is the request as fetch
 * was given it, for a test about its AbortSignal: an ask typed past is
 * cancelled.
 */
export type Answer = (call: Call, init?: RequestInit) => Response | Promise<Response>;

/** A JSON response, as the server sends one; a 204 carries no body. */
export function json(body: unknown, status = 200): Response {
	return new Response(status === 204 ? null : JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}

/**
 * The call a stubbed fetch was given. A JSON body is parsed; any other body —
 * plain text, a FormData — is kept as it was sent. No body is null.
 */
export function callOf(input: RequestInfo | URL, init?: RequestInit): Call {
	return { url: String(input), method: init?.method ?? 'GET', body: bodyOf(init?.body) };
}

function bodyOf(body: BodyInit | null | undefined): unknown {
	if (body === undefined || body === null) return null;
	if (typeof body !== 'string') return body;
	try {
		return JSON.parse(body);
	} catch {
		return body;
	}
}

/**
 * Answers each request with the next answer in turn, and the last one for
 * every request after: a load, then a poll that fails, then the polls that
 * follow. An answer may reject, as the network does.
 */
export function inTurn(...answers: Answer[]): Answer {
	let n = 0;
	return (call) => answers[Math.min(n++, answers.length - 1)](call);
}

/**
 * Answers by path: the route whose prefix of the request's URL is LONGEST, so
 * a route and the one under it can both be given. A route returns the JSON to
 * answer with; a request no route takes is a 404.
 */
export function byPath(routes: Record<string, (call: Call) => unknown>): Answer {
	const keys = Object.keys(routes).sort((a, b) => b.length - a.length);
	return (call) => {
		const key = keys.find((k) => call.url.startsWith(k));
		if (!key) return json({ error: { code: 'not_found', message: 'no route' } }, 404);
		return json(routes[key](call));
	};
}

/**
 * Stand in for the server: every request is recorded, then answered by
 * `answer`. Returns the record, which fills as the page asks. With no answer
 * every request gets a 204, the server's reply to a write.
 *
 * Undo it with `vi.unstubAllGlobals()` in an afterEach, as for any stub.
 */
export function fakeFetch(answer: Answer = () => json(null, 204)): Call[] {
	const calls: Call[] = [];
	vi.stubGlobal(
		'fetch',
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const call = callOf(input, init);
			calls.push(call);
			return answer(call, init);
		})
	);
	return calls;
}

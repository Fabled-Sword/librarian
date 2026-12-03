// The one way this app talks to its server.
//
// Every call goes through `request`, so the error envelope is unpacked in one
// place and a component never sees a raw Response. The alternative — each
// caller doing its own `res.ok` check — is how half the app ends up showing
// "[object Object]" and the other half showing nothing.
//
// THE DISTINCTION THIS FILE EXISTS FOR: a failed request is one of two very
// different things, and most apps render them identically.
//
//   ApiError     — the server answered, and said no. "Wrong password" is a
//                  thing the person can fix by typing something else.
//   NetworkError — nothing answered. The server is down, the connection is
//                  gone, or it took too long. Nothing the person types will
//                  help, and telling them their password is wrong is a lie
//                  that sends them to reset a password that was fine.
//
// Callers branch on the class, never on the message.

/** How long to wait before deciding nothing is coming back. */
const REQUEST_TIMEOUT_MS = 15_000;

/** How long a request that works through the whole shelf may take (api.postLong, api.getLong). */
const LONG_REQUEST_TIMEOUT_MS = 15 * 60_000;

/** The server answered with a failure status and an error envelope. */
export class ApiError extends Error {
	constructor(
		readonly status: number,
		/** Stable machine token — branch on this, never on `message`. */
		readonly code: string,
		message: string,
		/** Per-field problems from a 422, keyed by the field name we sent. */
		readonly fields: Record<string, string> = {},
		/** Echoed by the server so a screenshot can be tied to a log line. */
		readonly requestId = ''
	) {
		super(message);
		this.name = 'ApiError';
	}
}

/** Nothing answered: offline, server down, DNS gone, or past the deadline. */
export class NetworkError extends Error {
	constructor(message = 'Could not reach the server.') {
		super(message);
		this.name = 'NetworkError';
	}
}

type ErrorEnvelope = {
	error?: { code?: string; message?: string; fields?: Record<string, string> };
	request_id?: string;
};

/**
 * The request's deadline, ended early too when the caller cancels — a search
 * the reader has typed past, so the server stops working on it rather
 * than answering nobody.
 */
function deadline(timeoutMs: number, cancel?: AbortSignal): AbortSignal {
	const timeout = AbortSignal.timeout(timeoutMs);
	if (!cancel) return timeout;
	const either = new AbortController();
	for (const s of [timeout, cancel]) {
		if (s.aborted) either.abort();
		else s.addEventListener('abort', () => either.abort(), { once: true });
	}
	return either.signal;
}

async function request<T>(
	method: string,
	path: string,
	body?: unknown,
	timeoutMs = REQUEST_TIMEOUT_MS,
	cancel?: AbortSignal
): Promise<T> {
	let res: Response;
	try {
		res = await fetch(path, {
			method,
			headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
			body: body === undefined ? undefined : JSON.stringify(body),
			// Cookies are the browser's credential and fetch does not send them
			// cross-origin by default. Same-origin here, but stated explicitly
			// so moving the API to another host fails loudly rather than by
			// everyone silently being logged out.
			credentials: 'same-origin',
			// A wait that can fail to answer carries a deadline.
			// fetch's default is to wait forever, which presents as a button
			// that spins until the tab is closed.
			signal: deadline(timeoutMs, cancel)
		});
	} catch {
		// fetch rejects for exactly one class of reason: the request never
		// completed. A 500 does NOT land here — it resolves normally with
		// ok=false, which is why this catch can be unconditional.
		throw new NetworkError();
	}

	if (res.status === 204) return undefined as T;

	if (!res.ok) {
		// A failure body should always be an envelope, but a proxy returning
		// its own error page is a real thing that happens, so parsing must not
		// be the thing that throws.
		let env: ErrorEnvelope = {};
		try {
			env = (await res.json()) as ErrorEnvelope;
		} catch {
			/* keep the empty envelope; the status still carries meaning */
		}
		throw new ApiError(
			res.status,
			env.error?.code ?? 'unknown',
			env.error?.message ?? `The server returned ${res.status}.`,
			env.error?.fields ?? {},
			env.request_id ?? ''
		);
	}

	return (await res.json()) as T;
}

export const api = {
	/** A read; `cancel` ends it early, as a search typed past is ended. */
	get: <T>(path: string, cancel?: AbortSignal) =>
		request<T>('GET', path, undefined, REQUEST_TIMEOUT_MS, cancel),
	post: <T>(path: string, body?: unknown) => request<T>('POST', path, body),
	/**
	 * A POST that does real work before it answers — restoring every book
	 * from its sidecar reads the whole shelf. Still a deadline, just one sized
	 * for the job rather than for a page load.
	 */
	postLong: <T>(path: string, body?: unknown) =>
		request<T>('POST', path, body, LONG_REQUEST_TIMEOUT_MS),
	/** A read that walks the whole shelf before it answers, as a preview does. */
	getLong: <T>(path: string) => request<T>('GET', path, undefined, LONG_REQUEST_TIMEOUT_MS),
	patch: <T>(path: string, body?: unknown) => request<T>('PATCH', path, body),
	put: <T>(path: string, body?: unknown) => request<T>('PUT', path, body),
	del: <T>(path: string) => request<T>('DELETE', path)
};

/**
 * The message to show a person for any failure from this module.
 *
 * Use this instead of `err.message` in a catch: it is the single place that
 * decides how a network failure is worded, so the wording cannot drift between
 * the login screen and everywhere else.
 */
export function messageFor(err: unknown, fallback = 'Something went wrong.'): string {
	if (err instanceof NetworkError) {
		return 'Could not reach the server. It may be restarting — check your connection and try again.';
	}
	if (err instanceof ApiError) return err.message;
	return fallback;
}

/**
 * The per-field problems a failed save came back with, or null when it carried
 * none — a 422's `fields`, keyed by the name we sent. Null rather than {} so
 * the caller's two outcomes read as two: a message beside each field, or one
 * message for the whole save (messageFor). `fieldsOf(err)?.token || …` reads
 * one field.
 */
export function fieldsOf(err: unknown): Record<string, string> | null {
	if (err instanceof ApiError && Object.keys(err.fields).length > 0) return err.fields;
	return null;
}

// ---------- shapes ----------

export type User = {
	id: string;
	username: string;
	display_name: string;
	is_admin: boolean;
	/**
	 * Whether this person holds the manage right on any library — which is what
	 * decides whether pressing Want writes a want or opens a request.
	 * Separate from `is_admin`: a non-admin manager exists, and so does an
	 * admin who manages nothing.
	 */
	manages_any: boolean;
	/** Languages this person reads, first one primary. Their shelves are filtered by it. */
	languages?: string[];
	created_at: string;
};

/** A row of /api/users: everyone with an account here, as the admin sees them. */
export type Member = Pick<User, 'id' | 'username' | 'display_name' | 'is_admin'>;

export type SetupStatus = {
	open: boolean;
	closes_at: string | null;
};

export type AuthResult = {
	user: User;
	token: string;
	expires_at: string;
};

export type Page<T> = {
	items: T[];
	/** A keyset list's position after this page; absent at the end. */
	next_cursor?: string;
	/** A numbered list's next page to ask for; absent at the end. */
	next_page?: number;
	/**
	 * How many items the whole result holds, on endpoints that can say. Absent
	 * rather than zero on the ones that do not count.
	 */
	total?: number;
};

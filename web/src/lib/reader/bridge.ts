// THE READER'S BRIDGE: the ebook reader hosted in another
// app — the Android client shows it in a WebView rather than
// drawing books a second way. docs/reader-bridge.md is the contract for the
// host; this is the reader's half of it.
//
// The host opens /books/{id}/read?embed and hands the page a MessagePort.
// From then on the reader talks to the host and to nothing else: every
// request it would send the server goes to the host instead, which answers
// from the server when online and from its own store when not, and queues
// the reader's writes to replay. The host also hears where the reader is and
// what it has selected, and can turn the page — without the slide, for a page
// curl it draws itself over the page.
import { ApiError, NetworkError } from '#lib/api.ts';
import type { BookSource, Opened, Relocation, Selected } from './engine';

/** Bumped when a message changes shape. The host says which it speaks; the reader answers with its own. */
export const BRIDGE_VERSION = 1;

/** The message on the window that hands the reader its port. */
export const CONNECT = 'fl-reader:connect';

/** A host that never answers is a failed request, not a reader stuck waiting. */
const REQUEST_WITHIN_MS = 30_000;
/** How long the page waits for the host to connect before saying it is not hosted. */
const CONNECT_WITHIN_MS = 10_000;

/** What the reader asks of the server, as the api client asks it. */
export type Transport = {
	get<T>(path: string): Promise<T>;
	post<T>(path: string, body?: unknown): Promise<T>;
	put<T>(path: string, body?: unknown): Promise<T>;
	del<T>(path: string): Promise<T>;
};

/** Host to reader. */
export type HostMessage =
	| {
			type: typeof CONNECT;
			version: number;
			/**
			 * The book's file, when the host has it: a URL it serves (an
			 * offline copy behind its asset loader), or the bytes. Left out, the
			 * reader streams the file the server lists.
			 */
			source?: { url?: string; bytes?: ArrayBuffer; format: string };
			/**
			 * Whether the host curls the page as it turns, when it can draw a
			 * curl at all. Left out by a host that cannot, and then the reader
			 * offers no such choice.
			 */
			curl?: boolean;
	  }
	| {
			type: 'response';
			id: number;
			/** The HTTP status the server gave, or the host stands in for. */
			status: number;
			body?: unknown;
	  }
	| { type: 'turn'; dir: 1 | -1; animate?: boolean }
	| { type: 'goTo'; target: string };

/** Reader to host. */
export type ReaderMessage =
	| { type: 'ready'; version: number }
	| { type: 'request'; id: number; method: string; path: string; body?: unknown }
	| { type: 'opened'; title: string; fixed: boolean; toc: Opened['toc'] }
	| { type: 'relocate'; relocation: Relocation }
	| { type: 'select'; selected: Selected | null }
	/** A turn has finished and the new page is on the screen: the moment to snapshot it. */
	| { type: 'drawn' }
	| { type: 'error'; message: string }
	/** Hosted with the page curl on, a turn is the host's: it draws the curl, then sends `turn` back. */
	| { type: 'turn'; dir: 1 | -1 }
	/** The reader's own way back was pressed: the host closes the reader. */
	| { type: 'close' }
	/** The reader chose whether the page curls; the host keeps it. */
	| { type: 'curl'; on: boolean }
	/** Copy this to the clipboard: the host's, since a WebView's own may be refused. */
	| { type: 'copy'; text: string }
	/**
	 * Whether the host may take a sideways drag across the page, to draw a
	 * page curl that follows the finger: only while reading a page at a
	 * time with the curl on, and nothing else wants the finger.
	 */
	| { type: 'gestures'; host: boolean }
	/**
	 * Where the spine is while two pages lie side by side, as a share of
	 * the page's width; null for one page. A host's curl turns one page of
	 * the two, hinged at the spine. Sent when it changes.
	 */
	| { type: 'spread'; spine: number | null };

/**
 * A message as it arrives: an object from a browser host, or the JSON of one
 * from Android, whose WebMessage carries only strings. Anything unreadable is
 * nothing.
 */
export function readMessage<T>(data: unknown): T | undefined {
	if (typeof data !== 'string') return (data ?? undefined) as T | undefined;
	try {
		return JSON.parse(data) as T;
	} catch {
		return undefined;
	}
}

/** A MessagePort, as the reader uses one — the browser's, or a test's. */
export type PortLike = {
	postMessage(message: unknown, transfer?: Transferable[]): void;
	onmessage: ((e: MessageEvent) => void) | null;
	close?(): void;
};

/** The reader's end of the bridge. A Transport, so the reader's requests go through it unchanged. */
export class Bridge implements Transport {
	#port: PortLike;
	#next = 1;
	#waiting = new Map<number, { resolve: (v: unknown) => void; reject: (e: Error) => void }>();
	#handlers: ((m: HostMessage) => void)[] = [];

	constructor(port: PortLike) {
		this.#port = port;
		port.onmessage = (e) => {
			const m = readMessage<HostMessage>(e.data);
			if (m) this.#receive(m);
		};
	}

	/** As JSON: an Android host's port takes strings and nothing else. */
	send(message: ReaderMessage) {
		this.#port.postMessage(JSON.stringify(message));
	}

	/** Every message the host sends that is not an answer to a request. */
	listen(handler: (m: HostMessage) => void) {
		this.#handlers.push(handler);
	}

	#receive(m: HostMessage) {
		if (m?.type !== 'response') {
			for (const h of this.#handlers) h(m);
			return;
		}
		const waiting = this.#waiting.get(m.id);
		if (!waiting) return;
		this.#waiting.delete(m.id);
		if (m.status >= 200 && m.status < 300) {
			waiting.resolve(m.body);
			return;
		}
		// The server's error envelope, as the api client unpacks it; a host
		// that is offline and cannot stand in answers 0, which is no answer.
		if (m.status === 0) {
			waiting.reject(new NetworkError());
			return;
		}
		const env = (m.body ?? {}) as {
			error?: { code?: string; message?: string; fields?: Record<string, string> };
		};
		waiting.reject(
			new ApiError(
				m.status,
				env.error?.code ?? 'error',
				env.error?.message ?? 'The app could not do that.',
				env.error?.fields
			)
		);
	}

	request<T>(method: string, path: string, body?: unknown): Promise<T> {
		const id = this.#next++;
		return new Promise<T>((resolve, reject) => {
			const timer = setTimeout(() => {
				if (this.#waiting.delete(id)) reject(new NetworkError('The app did not answer.'));
			}, REQUEST_WITHIN_MS);
			this.#waiting.set(id, {
				resolve: (v) => {
					clearTimeout(timer);
					resolve(v as T);
				},
				reject: (e) => {
					clearTimeout(timer);
					reject(e);
				}
			});
			this.send({ type: 'request', id, method, path, body });
		});
	}

	get = <T>(path: string) => this.request<T>('GET', path);
	post = <T>(path: string, body?: unknown) => this.request<T>('POST', path, body);
	put = <T>(path: string, body?: unknown) => this.request<T>('PUT', path, body);
	del = <T>(path: string) => this.request<T>('DELETE', path);

	close() {
		for (const w of this.#waiting.values())
			w.reject(new NetworkError('The app closed the reader.'));
		this.#waiting.clear();
		this.#port.close?.();
	}
}

/** The book's file the host handed over, as an engine opens it. */
export function hostSource(
	source: Extract<HostMessage, { type: typeof CONNECT }>['source']
): BookSource | undefined {
	if (!source || (!source.url && !source.bytes)) return undefined;
	return { url: source.url ?? '', bytes: source.bytes, format: source.format };
}

/**
 * Waits for the host to connect: a CONNECT message on the window, carrying
 * the port the bridge runs over. Answers `ready` on it at once.
 */
export function awaitHost(
	win: Pick<Window, 'addEventListener' | 'removeEventListener'> = window,
	within = CONNECT_WITHIN_MS
): Promise<{ bridge: Bridge; source?: BookSource; curl?: boolean }> {
	return new Promise((resolve, reject) => {
		const timer = setTimeout(() => {
			win.removeEventListener('message', onMessage);
			reject(new Error('This page is opened by the Fabled Librarian app.'));
		}, within);
		function onMessage(e: Event) {
			const { ports } = e as MessageEvent;
			const data = readMessage<HostMessage>((e as MessageEvent).data);
			if (data?.type !== CONNECT || !ports?.[0]) return;
			clearTimeout(timer);
			win.removeEventListener('message', onMessage);
			const bridge = new Bridge(ports[0]);
			bridge.send({ type: 'ready', version: BRIDGE_VERSION });
			const connect = data as HostMessage & { type: typeof CONNECT };
			resolve({
				bridge,
				source: hostSource(connect.source),
				curl: typeof connect.curl === 'boolean' ? connect.curl : undefined
			});
		}
		win.addEventListener('message', onMessage);
	});
}

/** Two frames: the turn painted, not merely begun. */
export const painted = () =>
	new Promise<void>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done())));

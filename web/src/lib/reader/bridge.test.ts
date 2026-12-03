import { afterEach, describe, expect, it, vi } from 'vitest';

import { ApiError, NetworkError } from '#lib/api.ts';
import { BRIDGE_VERSION, Bridge, CONNECT, awaitHost, type PortLike } from './bridge';

// THE BRIDGE'S CONTRACT (docs/reader-bridge.md), from the
// host's side: a real MessageChannel, the host holding one end and the
// reader the other, as the Android WebView's WebMessagePort pair does.

const open: MessagePort[] = [];
function channel() {
	const c = new MessageChannel();
	open.push(c.port1, c.port2);
	return c;
}
afterEach(() => {
	for (const p of open.splice(0)) p.close();
	vi.useRealTimers();
});

/** The host's end: every message the reader sends, and a way to answer. */
function hostOf(port: MessagePort) {
	const heard: { type: string; [k: string]: unknown }[] = [];
	// The reader sends JSON, as an Android port carries nothing but strings.
	port.onmessage = (e) => {
		expect(typeof e.data).toBe('string');
		heard.push(JSON.parse(e.data));
	};
	const next = async (type: string) => {
		await vi.waitFor(() => expect(heard.some((m) => m.type === type)).toBe(true));
		return heard.find((m) => m.type === type)!;
	};
	return { heard, next, send: (m: unknown) => port.postMessage(m) };
}

/**
 * The window the reader listens on for the host's connect: what it is given
 * to listen with, and the listeners it has added and not yet taken away.
 */
function hostWindow() {
	const listening: ((e: Event) => void)[] = [];
	const win = {
		addEventListener: (_: string, fn: (e: Event) => void) => listening.push(fn),
		removeEventListener: (_: string, fn: (e: Event) => void) =>
			listening.splice(listening.indexOf(fn), 1)
	} as unknown as Window;
	return { win, listening };
}

describe('the reader hosted by another app', () => {
	it('answers the connect with its version, and takes the file the host hands over', async () => {
		const { port1: hostPort, port2: readerPort } = channel();
		const host = hostOf(hostPort);
		// The window the page listens on, as the host posts to it.
		const { win, listening } = hostWindow();
		const post = (e: unknown) => listening[0]?.(e as Event);

		const connected = awaitHost(win);
		const bytes = new ArrayBuffer(4);
		// Anything else on the window is not the host.
		post({ data: { type: 'something else' }, ports: [readerPort] });
		post({
			data: { type: CONNECT, version: 1, source: { bytes, format: 'epub' } },
			ports: [readerPort]
		});

		const { bridge, source, curl } = await connected;
		expect(source).toEqual({ url: '', bytes, format: 'epub' });
		// A host that said nothing of a page curl cannot draw one.
		expect(curl).toBeUndefined();
		expect(await host.next('ready')).toEqual({ type: 'ready', version: BRIDGE_VERSION });
		expect(listening).toHaveLength(0);
		bridge.close();
	});

	it('hears whether the host curls the page, when the host can', async () => {
		const { port2: readerPort } = channel();
		const { win, listening } = hostWindow();
		const connected = awaitHost(win);
		listening[0]?.({
			data: JSON.stringify({ type: CONNECT, version: 1, curl: true }),
			ports: [readerPort]
		} as unknown as Event);
		const { bridge, curl } = await connected;
		expect(curl).toBe(true);
		bridge.close();
	});

	it('says it is not hosted when no host connects in time', async () => {
		vi.useFakeTimers();
		const win = { addEventListener() {}, removeEventListener() {} } as unknown as Window;
		const waiting = awaitHost(win, 1000);
		vi.advanceTimersByTime(1000);
		await expect(waiting).rejects.toThrow('opened by the Fabled Librarian app');
	});

	it("sends every request to the host and takes the host's answer as the server's", async () => {
		const { port1: hostPort, port2: readerPort } = channel();
		const host = hostOf(hostPort);
		const bridge = new Bridge(readerPort as PortLike);

		const asked = bridge.put<{ ok: boolean }>('/api/books/b1/position', { value: '12' });
		const req = await host.next('request');
		expect(req).toMatchObject({
			method: 'PUT',
			path: '/api/books/b1/position',
			body: { value: '12' }
		});
		host.send({ type: 'response', id: req.id, status: 200, body: { ok: true } });
		expect(await asked).toEqual({ ok: true });
		bridge.close();
	});

	it("reads the server's refusal from its envelope, and no answer as offline", async () => {
		const { port1: hostPort, port2: readerPort } = channel();
		const host = hostOf(hostPort);
		const bridge = new Bridge(readerPort as PortLike);

		const refused = bridge.get('/api/books/nope');
		const offline = bridge.get('/api/books/b1');
		await vi.waitFor(() => expect(host.heard).toHaveLength(2));
		const [a, b] = host.heard;
		host.send({
			type: 'response',
			id: a.id,
			status: 404,
			body: { error: { code: 'not_found', message: 'No such book.' } }
		});
		host.send({ type: 'response', id: b.id, status: 0 });

		await expect(refused).rejects.toBeInstanceOf(ApiError);
		await expect(refused).rejects.toMatchObject({ status: 404, code: 'not_found' });
		await expect(offline).rejects.toBeInstanceOf(NetworkError);
		bridge.close();
	});

	it('gives up on a host that never answers', async () => {
		vi.useFakeTimers();
		const port: PortLike = { postMessage() {}, onmessage: null };
		const asked = new Bridge(port).get('/api/books/b1');
		vi.advanceTimersByTime(30_000);
		await expect(asked).rejects.toThrow('The app did not answer.');
	});

	it("reads an Android host's messages, which are JSON strings", async () => {
		const { port1: hostPort, port2: readerPort } = channel();
		const host = hostOf(hostPort);
		const { win, listening } = hostWindow();

		const connected = awaitHost(win);
		listening[0]?.({
			data: JSON.stringify({ type: CONNECT, version: 1 }),
			ports: [readerPort]
		} as unknown as Event);
		const { bridge, source } = await connected;
		expect(source).toBeUndefined();
		await host.next('ready');

		const asked = bridge.get<{ id: string }>('/api/books/b1');
		const req = await host.next('request');
		host.send(JSON.stringify({ type: 'response', id: req.id, status: 200, body: { id: 'b1' } }));
		expect(await asked).toEqual({ id: 'b1' });
		// Something that is not JSON is not a message, and breaks nothing.
		host.send('not json');
		bridge.close();
	});

	it('passes what the host says to whoever listens, and not the answers', async () => {
		const { port1: hostPort, port2: readerPort } = channel();
		const host = hostOf(hostPort);
		const bridge = new Bridge(readerPort as PortLike);
		const said: unknown[] = [];
		bridge.listen((m) => said.push(m));

		host.send({ type: 'response', id: 99, status: 200 });
		host.send({ type: 'turn', dir: 1, animate: false });
		await vi.waitFor(() => expect(said).toEqual([{ type: 'turn', dir: 1, animate: false }]));
		bridge.close();
	});
});

// The address bar and the navigation a web test drives: a stand-in for both
// `$app/state` and `$app/navigation`. A test file mocks them with this module
// and moves the page by setting `nav`:
//
//   vi.mock('$app/state', () => import('#lib/nav.testsupport.ts'));
//   vi.mock('$app/navigation', () => import('#lib/nav.testsupport.ts'));
//   import { nav } from '#lib/nav.testsupport.ts';
//
//   beforeEach(() => nav.at('http://librarian.test/settings'));
//   ...
//   expect(nav.goto).toHaveBeenCalledWith('/settings?tab=people', { replaceState: true });
//
// The mock factories import it rather than close over a variable: vi.mock is
// hoisted above the file's imports and its other statements, so a factory
// reading a plain `let` of the test file meets it uninitialised.

import { vi } from 'vitest';

export const nav = {
	url: new URL('http://librarian.test/'),
	params: {} as Record<string, string>,
	/** Every goto the page made, with its arguments. */
	goto: vi.fn(),
	/** Stand at this address, with these route params. */
	at(href: string, params: Record<string, string> = {}) {
		this.url = new URL(href);
		this.params = params;
		this.goto.mockReset();
	}
};

/** `$app/state`'s page, as far as these pages read it. */
export const page = {
	get url() {
		return nav.url;
	},
	get params() {
		return nav.params;
	}
};

/**
 * `$app/navigation`'s goto: recorded with the arguments it was given, and
 * goes nowhere. It answers what nav.goto answers, so a test can make it
 * reject (`nav.goto.mockRejectedValueOnce(...)`) the way a goto to a page that
 * does not exist does.
 */
export function goto(...args: [to: URL | string, opts?: object]): Promise<void> {
	return nav.goto(...args);
}

/** `$app/navigation`'s afterNavigate: no navigation happens, so it never runs. */
export function afterNavigate(): void {}

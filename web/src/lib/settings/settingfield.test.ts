import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';

import SettingGroups from './SettingGroups.svelte';
import { LIBRARY_GROUPS, TIDY_GROUPS, fill } from './groups';
import type { Setting } from './types';
import { fakeFetch, json } from '#lib/fetch.testsupport.ts';

// Settings grouped by purpose and shaped to their value: a switch saves when
// flipped, a short box offers Save only once it has changed, and nothing the
// server sends goes missing from the screen.

function setting(over: Partial<Setting>): Setting {
	return {
		key: 'scan.interval',
		label: 'Scan every',
		help: '',
		kind: 'duration',
		value: '1h',
		default: '1h',
		secret: false,
		has_value: true,
		is_default: true,
		...over
	};
}

afterEach(() => vi.unstubAllGlobals());

describe('grouping', () => {
	it('orders a group as it names its keys, and drops a group with nothing in it', () => {
		const items = [
			setting({ key: 'tidy.history', label: 'History' }),
			setting({ key: 'tidy.scans', label: 'Scans' })
		];
		const out = fill(TIDY_GROUPS, items);
		expect(out.map((g) => g.group.id)).toEqual(['tidy']);
		expect(out[0].settings.map((s) => s.key)).toEqual(['tidy.scans', 'tidy.history']);
	});

	it('puts a setting no group names under Other, but never one with a tab of its own', () => {
		const items = [
			setting({ key: 'scan.interval' }),
			setting({ key: 'brand.new', label: 'Something new' }),
			setting({ key: 'email.smtp_host', label: 'SMTP server', kind: 'string' }),
			setting({ key: 'tidy.scans', label: 'Scans' })
		];
		const out = fill(LIBRARY_GROUPS, items, true);
		expect(out.map((g) => g.group.id)).toEqual(['scanning', 'other']);
		expect(out[1].settings.map((s) => s.key)).toEqual(['brand.new']);
	});
});

describe('a setting shaped to its value', () => {
	it('flips a switch and saves it at once, with no Save button', async () => {
		const calls = fakeFetch(() => json(null, 204));
		const reload = vi.fn(async () => {});
		render(SettingGroups, {
			groups: [{ id: 'switches', title: 'Switches', blurb: '', keys: ['example.switch'] }],
			items: [
				setting({
					key: 'example.switch',
					label: 'Turn the example on',
					kind: 'bool',
					value: 'true',
					default: 'true'
				})
			],
			reload
		});
		const sw = screen.getByRole('switch', { name: /Turn the example on/ });
		expect(sw).toHaveAttribute('aria-checked', 'true');
		expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument();

		await fireEvent.click(sw);
		await waitFor(() => expect(calls).not.toHaveLength(0));
		const { url, body } = calls[0];
		expect(url).toBe('/api/settings/example.switch');
		expect(body).toEqual({ value: 'false' });
		expect(sw).toHaveAttribute('aria-checked', 'false');
	});

	it('offers Save on a time only once it has been changed', async () => {
		fakeFetch(() => json(null, 204));
		render(SettingGroups, {
			groups: LIBRARY_GROUPS,
			items: [setting({})],
			reload: async () => {}
		});
		expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument();
		await fireEvent.input(screen.getByLabelText(/Scan every/), { target: { value: '2h' } });
		expect(await screen.findByRole('button', { name: 'Save' })).toBeInTheDocument();
	});

	// ONE LINE A SETTING: the why behind a (?), what it does to
	// files in sight.
	it('keeps the explanation behind its (?) and the warning in sight', async () => {
		render(SettingGroups, {
			groups: LIBRARY_GROUPS,
			items: [
				setting({
					label: 'Scan every',
					help: 'How often each folder is walked.',
					warning: 'Every walk opens each file.',
					value: '24h',
					default: '24h',
					min: '0s',
					max: '168h'
				})
			],
			reload: async () => {}
		});
		expect(screen.getByText('Every walk opens each file.')).toBeInTheDocument();
		expect(screen.queryByText(/How often each folder is walked/)).not.toBeInTheDocument();

		await fireEvent.click(screen.getByRole('button', { name: 'About Scan every' }));
		expect(screen.getByRole('note')).toHaveTextContent(
			'How often each folder is walked. Between 0s and 168h.'
		);
	});
});

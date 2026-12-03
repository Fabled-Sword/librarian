import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';
import { describe, expect, it, vi } from 'vitest';

import ConfirmInline from './ConfirmInline.svelte';

// The second press of every two-step action, and the keys it answers
// to — the same on all eleven screens that use it.

const text = (s: string) => createRawSnippet(() => ({ render: () => `<span>${s}</span>` }));

function open(props: Record<string, unknown> = {}) {
	const onconfirm = vi.fn();
	const oncancel = vi.fn();
	render(ConfirmInline, {
		children: text('Remove Audiobooks? No files on disk are touched.'),
		confirm: 'Yes, remove it',
		onconfirm,
		oncancel,
		...props
	});
	return { onconfirm, oncancel };
}

describe('ConfirmInline', () => {
	it('says what will happen, and acts only on the confirm', async () => {
		const { onconfirm, oncancel } = open();
		expect(screen.getByText(/No files on disk are touched/)).toBeTruthy();

		await fireEvent.click(screen.getByRole('button', { name: 'Yes, remove it' }));
		expect(onconfirm).toHaveBeenCalledOnce();
		expect(oncancel).not.toHaveBeenCalled();
	});

	it('opens on the way out, never on the button that acts', async () => {
		open();
		const keep = screen.getByRole('button', { name: 'Keep it' });
		await waitFor(() => expect(document.activeElement).toBe(keep));
	});

	it('backs out on Escape', async () => {
		const { onconfirm, oncancel } = open();
		await fireEvent.keyDown(screen.getByRole('button', { name: 'Keep it' }), { key: 'Escape' });
		expect(oncancel).toHaveBeenCalledOnce();
		expect(onconfirm).not.toHaveBeenCalled();
	});

	it('holds both buttons while the action runs, and says so', async () => {
		const { oncancel } = open({ busy: true, busyLabel: 'Removing…' });
		const go = screen.getByRole('button', { name: 'Removing…' }) as HTMLButtonElement;
		const back = screen.getByRole('button', { name: 'Keep it' }) as HTMLButtonElement;
		expect(go.disabled).toBe(true);
		expect(back.disabled).toBe(true);

		// Escape cannot pull the confirm away from an action already under way.
		await fireEvent.keyDown(back, { key: 'Escape' });
		expect(oncancel).not.toHaveBeenCalled();
	});

	it('holds the confirm until its fields are settled, and opens on the field', async () => {
		open({
			ready: false,
			fields: createRawSnippet(() => ({
				render: () => '<input aria-label="Type erase to confirm" />'
			}))
		});
		expect(
			(screen.getByRole('button', { name: 'Yes, remove it' }) as HTMLButtonElement).disabled
		).toBe(true);
		const field = screen.getByRole('textbox', { name: 'Type erase to confirm' });
		await waitFor(() => expect(document.activeElement).toBe(field));
	});
});

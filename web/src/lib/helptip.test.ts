import { fireEvent, render, screen } from '@testing-library/svelte';
import { createRawSnippet, tick } from 'svelte';
import { describe, expect, it } from 'vitest';

import HelpTip from './HelpTip.svelte';

// The (?) beside a setting: opens on a press or a mouse hovering, and
// the press is the one a phone has.

const why = createRawSnippet(() => ({ render: () => '<span>Because the library changes.</span>' }));

// jsdom has no PointerEvent, so fireEvent's pointerType would be dropped and
// every pointer would look like neither a mouse nor a finger.
async function pointer(el: HTMLElement, type: string, pointerType: string) {
	const e = new Event(type);
	Object.defineProperty(e, 'pointerType', { value: pointerType });
	el.dispatchEvent(e);
	await tick();
}

function draw() {
	render(HelpTip, { label: 'Scan every', children: why });
	return screen.getByRole('button', { name: 'About Scan every' });
}

describe('HelpTip', () => {
	it('keeps the explanation out of the way until asked', () => {
		const q = draw();
		expect(q).toHaveAttribute('aria-expanded', 'false');
		expect(screen.queryByText('Because the library changes.')).not.toBeInTheDocument();
	});

	it('opens on a press and stays open until pressed again', async () => {
		const q = draw();
		await fireEvent.click(q);
		expect(q).toHaveAttribute('aria-expanded', 'true');
		expect(screen.getByRole('note')).toHaveTextContent('Because the library changes.');
		expect(q.getAttribute('aria-controls')).toBe(screen.getByRole('note').id);
		await fireEvent.click(q);
		expect(screen.queryByRole('note')).not.toBeInTheDocument();
	});

	it('closes on Escape, and on a press anywhere else', async () => {
		const q = draw();
		await fireEvent.click(q);
		await fireEvent.keyDown(window, { key: 'Escape' });
		expect(screen.queryByRole('note')).not.toBeInTheDocument();

		await fireEvent.click(q);
		await fireEvent.pointerDown(document.body);
		expect(screen.queryByRole('note')).not.toBeInTheDocument();
	});

	it('opens while a mouse hovers, and not for a touch', async () => {
		const q = draw();
		const tip = q.parentElement as HTMLElement;
		await pointer(tip, 'pointerenter', 'touch');
		expect(screen.queryByRole('note')).not.toBeInTheDocument();
		await pointer(tip, 'pointerenter', 'mouse');
		expect(screen.getByRole('note')).toBeInTheDocument();
		await pointer(tip, 'pointerleave', 'mouse');
		expect(screen.queryByRole('note')).not.toBeInTheDocument();
	});
});

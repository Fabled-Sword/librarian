import { fireEvent, render, screen } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';

import NumberStepper from './NumberStepper.svelte';

// A number a thumb can change: − and + step it and stop
// at its bounds, and the box still takes a typed number.

function stepper(props: Record<string, unknown>) {
	const box = { value: props.value as number | null };
	render(NumberStepper, {
		props: {
			label: 'proxies',
			...props,
			get value() {
				return box.value;
			},
			set value(v: number | null) {
				box.value = v;
			}
		}
	});
	return box;
}

const less = () => screen.getByRole('button', { name: 'Less proxies' });
const more = () => screen.getByRole('button', { name: 'More proxies' });

describe('NumberStepper', () => {
	it('steps by one each way', async () => {
		const box = stepper({ value: 1, min: 0, max: 10 });
		await fireEvent.click(more());
		expect(box.value).toBe(2);
		await fireEvent.click(less());
		await fireEvent.click(less());
		expect(box.value).toBe(0);
	});

	// A stepper that only adds would pass the first test half-way;
	// one that ignores the bounds would let the server refuse the save.
	it('stops at its bounds and says so', async () => {
		const box = stepper({ value: 10, min: '0', max: '10' });
		expect((more() as HTMLButtonElement).disabled).toBe(true);
		await fireEvent.click(more());
		expect(box.value).toBe(10);
		expect((less() as HTMLButtonElement).disabled).toBe(false);
	});

	it('steps a fraction without float dust', async () => {
		const box = stepper({ value: 0.85, min: 0.5, max: 1, step: 0.05 });
		await fireEvent.click(more());
		expect(box.value).toBe(0.9);
	});

	it('starts an empty box from its floor', async () => {
		const box = stepper({ value: null, min: 3, max: 100 });
		await fireEvent.click(more());
		expect(box.value).toBe(4);
	});

	it('still takes a typed number', async () => {
		const box = stepper({ value: 1 });
		await fireEvent.input(screen.getByRole('spinbutton'), { target: { value: '7' } });
		expect(box.value).toBe(7);
	});
});

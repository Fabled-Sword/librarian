import { describe, expect, it } from 'vitest';

import { QuietGate, levelOf, rateFor } from './silence';

describe('skipping silence', () => {
	it('hurries only once it has been quiet for a moment, and stops the instant speech returns', () => {
		const gate = new QuietGate();
		expect(gate.hurry(0.2, 0)).toBe(false); // speech
		expect(gate.hurry(0.001, 25)).toBe(false); // the gap between two words
		expect(gate.hurry(0.001, 150)).toBe(false);
		expect(gate.hurry(0.001, 225)).toBe(true); // a pause between sentences
		expect(gate.hurry(0.2, 250)).toBe(false); // speech again: at once
		// And the next quiet stretch is timed from its own start.
		expect(gate.hurry(0.001, 300)).toBe(false);
		expect(gate.hurry(0.001, 500)).toBe(true);
	});

	it('never plays slower than the listener chose', () => {
		expect(rateFor(1, false)).toBe(1);
		expect(rateFor(1.5, true)).toBe(4);
		expect(rateFor(1.2, false)).toBe(1.2);
	});

	it('measures a window of samples as its RMS level', () => {
		expect(levelOf(new Float32Array([0.5, -0.5, 0.5, -0.5]))).toBeCloseTo(0.5);
		expect(levelOf(new Float32Array(8))).toBe(0);
		expect(levelOf(new Float32Array(0))).toBe(0);
	});
});

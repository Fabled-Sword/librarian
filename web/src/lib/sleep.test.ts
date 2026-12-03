import { describe, expect, it } from 'vitest';

import { minutesLeft, sleepDue, sleepIn, SLEEP_OFF } from './sleep';

// The same cases as the phone's SleepTest, so the two players agree.
describe('the sleep timer', () => {
	it('comes at its time, and at the end of a chapter when the next begins', () => {
		expect(sleepDue(SLEEP_OFF, 1_000, 0)).toBe(false);
		expect(sleepDue({ kind: 'at', endsAt: 5_000 }, 4_999, 0)).toBe(false);
		expect(sleepDue({ kind: 'at', endsAt: 5_000 }, 5_000, 0)).toBe(true);
		expect(sleepDue({ kind: 'chapter', chapterStart: 100 }, 0, 100)).toBe(false);
		expect(sleepDue({ kind: 'chapter', chapterStart: 100 }, 0, 900)).toBe(true);
		expect(sleepDue({ kind: 'chapter', chapterStart: 100 }, 0, null)).toBe(false);
	});

	it('counts minutes left rounded up, and only for a countdown', () => {
		expect(minutesLeft({ kind: 'at', endsAt: 900_000 }, 0)).toBe(15);
		expect(minutesLeft({ kind: 'at', endsAt: 900_000 }, 899_999)).toBe(1);
		expect(minutesLeft({ kind: 'at', endsAt: 900_000 }, 999_999)).toBe(0);
		expect(minutesLeft({ kind: 'chapter', chapterStart: 0 }, 0)).toBeNull();
	});

	it('turns zero minutes into off', () => {
		expect(sleepIn(0, 500)).toEqual(SLEEP_OFF);
		expect(sleepIn(15, 500)).toEqual({ kind: 'at', endsAt: 900_500 });
	});
});

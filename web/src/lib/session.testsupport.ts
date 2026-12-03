// The web tests' signed-in people. Fourteen tests built the
// session's user by hand, each a copy of the User type at the time it was
// written; a field the type gains is now one edit here.

import type { User } from './api';

/** The operator: an admin, so managing every library. */
export function admin(over: Partial<User> = {}): User {
	return {
		id: 'u1',
		username: 'alex',
		display_name: 'Alex',
		is_admin: true,
		manages_any: true,
		created_at: '2026-09-04T00:00:00Z',
		...over
	};
}

/** A reader: no admin, and managing no library. */
export function reader(over: Partial<User> = {}): User {
	return admin({
		id: 'u2',
		username: 'reader',
		display_name: 'Reader',
		is_admin: false,
		manages_any: false,
		...over
	});
}

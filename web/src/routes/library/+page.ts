import { redirect } from '@sveltejs/kit';
import { LIBRARY_TABS } from './tabs.ts';

// /library is its first tab.
export function load() {
	redirect(307, LIBRARY_TABS[0].href);
}

<script lang="ts">
	// The Library: everything on the shelf, browsed by hand. Each tab is a page
	// of its own with pages beneath it (an author's, a series'), so the tabs are
	// links and the one lit is the section you are in, however deep.
	import { page } from '$app/state';
	import Tabs from '#lib/Tabs.svelte';
	import { LIBRARY_TABS, libraryTab } from './tabs.ts';

	let { children } = $props();

	const active = $derived(libraryTab(page.url.pathname));
</script>

<div class="tabs">
	<Tabs tabs={LIBRARY_TABS} {active} label="Browse the library" />
</div>

{@render children()}

<style>
	.tabs {
		margin: 0 0 var(--fs-space-6);
	}
</style>

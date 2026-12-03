<script lang="ts">
	import { untrack } from 'svelte';
	import GhostRows from '#lib/GhostRows.svelte';
	import { api, type Page } from '#lib/api.ts';
	import { Resource } from '#lib/resource.svelte.ts';
	import SettingGroups from './SettingGroups.svelte';
	import type { SettingGroup } from './groups';
	import type { Setting } from './types';

	// The tunables that belong to one section of Settings, loaded and
	// drawn as that section's groups. ONE loader for every section, so the
	// tunables of two sections cannot drift into two ways of showing a
	// setting.
	let {
		groups,
		other = false,
		label = 'the settings'
	}: {
		groups: SettingGroup[];
		/** Also show settings no group places, so none can go missing. */
		other?: boolean;
		/** What a failed load names: "Could not load {label}." */
		label?: string;
	} = $props();

	// The label names the section, which never changes under a mounted
	// block: read once, on purpose.
	const settings = new Resource<Setting>(
		() => api.get<Page<Setting>>('/api/settings'),
		untrack(() => `Could not load ${label}.`)
	);

	$effect(() => {
		settings.reload();
	});
</script>

{#if settings.loading}
	<GhostRows count={groups.reduce((n, g) => n + g.keys.length, 0)} label="Loading {label}" />
{:else if settings.error}
	<p class="fs-form-error" role="alert">{settings.error}</p>
{:else}
	<SettingGroups {groups} items={settings.items} {other} reload={() => settings.reload()} />
{/if}

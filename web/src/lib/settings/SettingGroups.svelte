<script lang="ts">
	import SettingField from './SettingField.svelte';
	import HardcoverAppSetup from './HardcoverAppSetup.svelte';
	import Forwarding from './Forwarding.svelte';
	import HardcoverHealth from './HardcoverHealth.svelte';
	import SignInBlocks from './SignInBlocks.svelte';
	import { fill, type SettingGroup } from './groups';
	import type { Setting } from './types';

	// Settings as sections by purpose, each a list of rows. Drawn for every
	// section by SettingsBlock, so no two sections drift into two looks.
	let {
		groups,
		items,
		other = false,
		reload
	}: {
		groups: SettingGroup[];
		items: Setting[];
		other?: boolean;
		reload: () => Promise<void>;
	} = $props();

	let error = $state('');
	const filled = $derived(fill(groups, items, other));
</script>

{#if error}
	<p class="fs-form-error" role="alert">{error}</p>
{/if}

{#each filled as { group, settings } (group.id)}
	<section class="fs-stack fs-stack--2 group" aria-labelledby="group-{group.id}">
		<header class="fs-stack fs-stack--1">
			<h3 id="group-{group.id}">{group.title}</h3>
			{#if group.blurb}<p class="muted">{group.blurb}</p>{/if}
		</header>
		<ul class="rows">
			{#each settings as s (s.key)}
				<li>
					<SettingField setting={s} {reload} onerror={(m) => (error = m)} />
				</li>
			{/each}
			{#if group.id === 'hardcover'}
				<!-- The steps to register Librarian on Hardcover, and a Test of
				     the saved client ID. -->
				<li><HardcoverAppSetup /></li>
				<!-- How much of the shelf Hardcover can name, and how sending to
				     readers' accounts is going: counts, never whose. -->
				<li><HardcoverHealth /></li>
			{:else if group.id === 'proxy'}
				<!-- The admin's own request, read by the saved count: the
				     check that the number is right. Read again when
				     the count is saved. -->
				<li><Forwarding hops={settings[0]?.value ?? ''} /></li>
			{:else if group.id === 'blocking'}
				<!-- The addresses those numbers stopped, and Unblock. -->
				<SignInBlocks />
			{/if}
		</ul>
	</section>
{/each}

<style>
	header p {
		margin: 0;
	}
	.rows {
		list-style: none;
		margin: 0;
		padding: 0;
		border: var(--fs-border);
		border-radius: var(--fs-radius-md);
		background: var(--fs-surface-raised);
	}
	.rows > li + li {
		border-top: var(--fs-border);
	}
</style>

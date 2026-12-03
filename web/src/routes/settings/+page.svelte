<script lang="ts">
	import PageHeader from '#lib/PageHeader.svelte';
	import Tabs, { tabFromURL } from '#lib/Tabs.svelte';
	import { api } from '#lib/api.ts';
	import { page } from '$app/state';

	import Email from '#lib/settings/Email.svelte';
	import Invites from '#lib/settings/Invites.svelte';
	import Libraries from '#lib/settings/Libraries.svelte';
	import Log from '#lib/settings/Log.svelte';
	import Maintenance from '#lib/settings/Maintenance.svelte';
	import People from '#lib/settings/People.svelte';
	import Providers from '#lib/settings/Providers.svelte';
	import SettingsBlock from '#lib/settings/SettingsBlock.svelte';
	import Tokens from '#lib/settings/Tokens.svelte';
	import { LIBRARY_GROUPS, METADATA_GROUPS, PEOPLE_GROUPS } from '#lib/settings/groups.ts';
	import { session } from '#lib/session.svelte.ts';

	// FIVE SECTIONS DOWN A RAIL, not ten tabs across the top. Each
	// section now holds everything about one thing — a library and how often
	// it is scanned, a person and how long they stay signed in — and General,
	// which held a setting from each, is gone into the sections it tuned.
	//
	// Ordered by the sequence a new operator needs them: make a library, then
	// people, then where the details come from.
	// Maintenance last, on purpose: it is the only section that does
	// something irreversible, and it should not sit next to a field you came
	// here to change. Log is below it: not a setting at all, but the books
	// earlier versions moved, shown only while there are any.
	type SectionID = 'libraries' | 'people' | 'metadata' | 'maintenance' | 'log';

	const SECTIONS: { id: SectionID; label: string }[] = [
		{ id: 'libraries', label: 'Libraries' },
		// Invites, API tokens and Email with the people they are for: every
		// one of them is "who may reach this server, and how".
		{ id: 'people', label: 'People' },
		{ id: 'metadata', label: 'Metadata' },
		{ id: 'maintenance', label: 'Maintenance' },
		{ id: 'log', label: 'Log' }
	];

	// The Log appears only while it has something in it. Nothing is added to
	// it any more, and the daily tidy clears it with the rest of the history.
	let hasLog = $state(false);
	const sections = $derived(hasLog ? SECTIONS : SECTIONS.filter((t) => t.id !== 'log'));
	$effect(() => {
		if (!session.user?.is_admin) return;
		api
			.get<{ counts?: { filing: number } }>('/api/log')
			.then((r) => (hasLog = (r.counts?.filing ?? 0) > 0))
			.catch(() => {});
	});

	// LOCAL STATE, seeded from the address once — deliberately not
	// $derived(page.url). Tabs writes the address with replaceState, which is
	// SHALLOW: page.url does not follow it, so a derived value kept reading
	// the query string the page was loaded with, and every tab click changed
	// the URL and left the panel alone.
	let active = $state<SectionID>(
		tabFromURL(
			page.url,
			SECTIONS.map((t) => t.id)
		) ?? 'libraries'
	);
</script>

<svelte:head>
	<title>Settings · Fabled Librarian</title>
</svelte:head>

{#if !session.user?.is_admin}
	<!-- Decorative, not security: every endpoint behind these screens is gated
	     by RequireAdmin server-side. This exists so a non-admin who follows a
	     link gets a sentence rather than five failed requests. -->
	<PageHeader title="Settings" inNavbar>These settings need an administrator account.</PageHeader>
{:else}
	<PageHeader title="Settings" inNavbar />

	<div class="layout">
		<div class="rail">
			<Tabs
				label="Settings"
				tabs={sections}
				{active}
				vertical
				inURL
				onSelect={(id) => (active = id)}
			/>
			<!-- Back into the setup steps: the same controls as the
			     sections above, in the order a new server needs them. -->
			<a class="guide" href="/setup">Setup guide</a>
		</div>

		<!-- One section at a time rather than all hidden with CSS: each part
		     loads its own data on mount, and keeping them all mounted would
		     fire every query on every visit to fill panels nobody is looking
		     at. -->
		<div class="panel">
			{#if active === 'people'}
				<People />
				<Invites />
				<SettingsBlock groups={PEOPLE_GROUPS} label="the sign-in settings" />
				<Tokens />
				<Email />
			{:else if active === 'metadata'}
				<Providers />
				<SettingsBlock groups={METADATA_GROUPS} label="the Hardcover settings" />
			{:else if active === 'maintenance'}
				<Maintenance />
			{:else if active === 'log'}
				<Log />
			{:else}
				<Libraries />
				<SettingsBlock groups={LIBRARY_GROUPS} other label="the library settings" />
			{/if}
		</div>
	</div>
{/if}

<style>
	/* The rail beside the section, sticky under the app header as the
	   review queue's index is, so a long section never scrolls it away. */
	.layout {
		display: grid;
		grid-template-columns: 13rem minmax(0, 1fr);
		gap: var(--fs-space-7);
		align-items: start;
	}
	.rail {
		position: sticky;
		top: calc(var(--fl-header-height, 0px) + var(--fs-space-4));
	}
	.guide {
		display: block;
		margin-top: var(--fs-space-4);
		padding-inline: var(--fs-space-3);
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
	}
	.panel {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-8);
		min-width: 0;
	}
	/* No side to put it on: the rail is a picker above the section. */
	@media (max-width: 600px) {
		.layout {
			grid-template-columns: minmax(0, 1fr);
			gap: var(--fs-space-5);
		}
		.rail {
			position: static;
		}
	}
</style>

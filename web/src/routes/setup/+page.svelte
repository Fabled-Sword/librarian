<script lang="ts">
	import PageHeader from '#lib/PageHeader.svelte';
	import AccountLanguages from '#lib/AccountLanguages.svelte';
	import HardcoverAccount from '#lib/HardcoverAccount.svelte';
	import Email from '#lib/settings/Email.svelte';
	import Invites from '#lib/settings/Invites.svelte';
	import Libraries from '#lib/settings/Libraries.svelte';
	import SettingsBlock from '#lib/settings/SettingsBlock.svelte';
	import ProviderKey from '#lib/settings/ProviderKey.svelte';
	import StatusChip from '#lib/StatusChip.svelte';
	import { api, type Page } from '#lib/api.ts';
	import { Resource } from '#lib/resource.svelte.ts';
	import { METADATA_GROUPS, type SettingGroup } from '#lib/settings/groups.ts';
	import { tabFromURL } from '#lib/Tabs.svelte';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { session } from '#lib/session.svelte.ts';

	// SETTING UP A NEW SERVER: a step-by-step wizard after the first admin
	// registers.
	//
	// AN INTRODUCTION TO SETTINGS, NEVER A SECOND HOME FOR THEM.
	// Every step is the very component its Settings section draws, saving
	// where Settings saves, so an answer given here is found later exactly
	// where it would have been — and a step done in Settings first already
	// shows done here. The wizard owns only the order and the words between.
	type StepID = 'languages' | 'libraries' | 'hardcover' | 'email' | 'people' | 'done';
	type Step = { id: StepID; title: string; optional: boolean };

	const STEPS: Step[] = [
		{ id: 'languages', title: 'Your languages', optional: false },
		{ id: 'libraries', title: 'Your libraries', optional: false },
		{ id: 'hardcover', title: 'Hardcover', optional: true },
		{ id: 'email', title: 'Email', optional: true },
		{ id: 'people', title: 'Invite people', optional: true },
		{ id: 'done', title: 'Ready', optional: false }
	];
	// "Step 2 of 5": the closing page is not a step anyone has to take.
	const COUNTED = STEPS.length - 1;

	// The settings chosen in code that a new operator should know were chosen:
	// shown on the last page with their own controls, so changing one is a
	// press here rather than a hunt through Settings later.
	const DEFAULTS: SettingGroup[] = [
		{
			id: 'defaults',
			title: 'Chosen for you',
			blurb: 'Each of these is also under Settings, where you can change it at any time.',
			keys: ['scan.interval', 'network.serve_mbps']
		}
	];

	// Seeded from the address once, as Settings' rail is, so a reload keeps
	// the step; moving on writes it back with replaceState, which page.url
	// does not follow — hence local state, not $derived(page.url).
	let current = $state<StepID>(
		tabFromURL(
			page.url,
			STEPS.map((s) => s.id),
			'step'
		) ?? 'languages'
	);
	// The server's own Hardcover key, which every lookup is made with. It is
	// a different thing from the app registration and the reader's linked
	// account below it, and without it nothing is looked up at all.
	type KeyedProvider = { code: string; label: string; has_api_key: boolean };
	const providers = new Resource<KeyedProvider>(
		() => api.get<Page<KeyedProvider>>('/api/providers'),
		'Could not load the Hardcover key.'
	);
	const hardcover = $derived(providers.items.find((p) => p.code === 'hardcover'));
	$effect(() => {
		if (current === 'hardcover' && session.user?.is_admin) void providers.reload();
	});

	const index = $derived(STEPS.findIndex((s) => s.id === current));
	const step = $derived(STEPS[index]);

	function go(to: number) {
		const next = STEPS[Math.max(0, Math.min(STEPS.length - 1, to))];
		current = next.id;
		const url = new URL(page.url.href);
		url.searchParams.set('step', next.id);
		goto(url, { shallow: true, replace: true });
		window.scrollTo?.({ top: 0 });
	}
</script>

<svelte:head>
	<title>Set up · Fabled Librarian</title>
</svelte:head>

{#if !session.user?.is_admin}
	<!-- Decorative, as Settings' is: every endpoint the steps call is gated
	     server-side. -->
	<PageHeader title="Set up Fabled Librarian"
		>Setting up the server needs an administrator account.</PageHeader
	>
{:else}
	<PageHeader title="Set up Fabled Librarian">
		{#if step.id === 'done'}
			That is everything this server needs to start.
		{:else}
			<span class="count">Step {index + 1} of {COUNTED}</span> — {step.title}{#if step.optional}<span
					class="optional"
				>
					(optional)</span
				>{/if}
		{/if}
	</PageHeader>

	<div class="step">
		{#if step.id === 'languages'}
			<p class="fs-lede">
				Books in these languages — and books whose language nobody knows — are what your shelves and
				search show. Each person who joins chooses their own.
			</p>
			<AccountLanguages />
		{:else if step.id === 'libraries'}
			<p class="fs-lede">
				A library is a folder your books are in: one for audiobooks, one for ebooks. Nothing is
				moved or copied when you add one — it is catalogued where it sits. Scan it once it is added,
				and a book you put in the folder later appears at the next scan.
			</p>
			<Libraries />
		{:else if step.id === 'hardcover'}
			<p class="fs-lede">
				Hardcover is where Fabled Librarian finds the details of a book — its series, cover and the
				other books by its author — and where your reading can be kept in step. Paste this server's
				key first; then, to keep your reading in step, register the app once and link your own
				account with a code.
			</p>
			{#if providers.error}
				<p class="fs-form-error" role="alert">{providers.error}</p>
			{:else if hardcover}
				<div class="fs-card">
					<div class="key-head">
						<span class="fs-name">This server's Hardcover key</span>
						{#if hardcover.has_api_key}<StatusChip tone="ok">Key saved</StatusChip>{/if}
					</div>
					<ProviderKey provider={hardcover} changed={() => providers.reload(true)}>
						Copy your API token from
						<a href="https://hardcover.app/account/api" target="_blank" rel="noopener noreferrer"
							>hardcover.app/account/api</a
						>. Every lookup this server makes uses it. It is also under Settings → Metadata.
					</ProviderKey>
				</div>
			{/if}
			<SettingsBlock groups={METADATA_GROUPS} label="the Hardcover settings" />
			<HardcoverAccount />
		{:else if step.id === 'email'}
			<p class="fs-lede">
				With a mail server set, invites and password resets are sent for you. Without one, you copy
				an invite link and send it yourself.
			</p>
			<Email />
		{:else if step.id === 'people'}
			<p class="fs-lede">
				Invite the people who will use this server. Each gets a link to choose their own username
				and password, and you decide which libraries they see under Settings → People.
			</p>
			<Invites />
		{:else}
			<SettingsBlock groups={DEFAULTS} label="the settings chosen for you" />
		{/if}
	</div>

	<nav class="moves" aria-label="Setup steps">
		{#if index > 0}
			<button type="button" class="fs-btn fs-btn--ghost" onclick={() => go(index - 1)}>Back</button>
		{/if}
		<span class="grow"></span>
		{#if step.id === 'done'}
			<a class="fs-btn" href="/">Go to your library</a>
		{:else}
			{#if step.optional}
				<button type="button" class="fs-btn fs-btn--ghost" onclick={() => go(index + 1)}
					>Skip</button
				>
			{/if}
			<button type="button" class="fs-btn" onclick={() => go(index + 1)}>Next</button>
		{/if}
	</nav>
{/if}

<style>
	.step {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-6);
		min-width: 0;
	}
	.count {
		font-variant-numeric: tabular-nums;
	}
	.key-head {
		display: flex;
		align-items: center;
		gap: var(--fs-space-3);
	}
	.optional {
		color: var(--fs-text-secondary);
	}
	.moves {
		display: flex;
		align-items: center;
		gap: var(--fs-space-3);
		margin-top: var(--fs-space-8);
		padding-top: var(--fs-space-5);
		border-top: var(--fs-border);
	}
	.grow {
		flex: 1;
	}
</style>

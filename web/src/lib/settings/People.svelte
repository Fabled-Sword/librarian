<script lang="ts">
	import GhostRows from '#lib/GhostRows.svelte';
	import { beat } from '#lib/stagger.ts';
	import { api, messageFor, type Page, type Member } from '#lib/api.ts';
	import { Resource } from '#lib/resource.svelte.ts';
	import LibraryGrant from './LibraryGrant.svelte';
	import { setLibraryAccess } from './access';

	// Who has an account, and which libraries each of them sees. NOT WHERE
	// ACCOUNTS ARE CREATED — that is Invites, because an account is made by
	// the person who accepts one, and an invite already carries the libraries
	// it grants. The same access can be set from a library under Libraries.

	type Grantable = {
		id: string;
		name: string;
		format: string;
		granted: boolean;
		can_manage: boolean;
	};

	const people = new Resource<Member>(
		() => api.get<Page<Member>>('/api/users'),
		'Could not load the people with accounts.'
	);
	void people.reload();

	// Whose libraries are open, and what they may do in each. Loaded when a
	// person is opened rather than for everyone up front.
	let openFor = $state('');
	let grants = $state<Grantable[]>([]);
	let grantsLoading = $state(false);
	let grantsError = $state('');

	async function toggle(person: Member) {
		if (openFor === person.id) {
			openFor = '';
			return;
		}
		openFor = person.id;
		grants = [];
		grantsError = '';
		await loadGrants(person.id);
	}

	async function loadGrants(userID: string) {
		grantsLoading = true;
		try {
			grants = (await api.get<Page<Grantable>>(`/api/users/${userID}/libraries`)).items;
		} catch (err) {
			grantsError = messageFor(err, 'Could not load which libraries they see.');
		} finally {
			grantsLoading = false;
		}
	}

	async function grant(userID: string, libraryID: string, access: boolean | null) {
		grantsError = '';
		try {
			await setLibraryAccess(libraryID, userID, access);
			await loadGrants(userID);
		} catch (err) {
			grantsError = messageFor(err, 'Could not change access.');
		}
	}
</script>

<section class="fs-stack fs-stack--4">
	<header>
		<h2>People</h2>
		<p class="muted lede">Everyone with an account here, and the libraries they see.</p>
	</header>

	{#if people.error}
		<p class="fs-form-error" role="alert">{people.error}</p>
	{:else if people.loading}
		<GhostRows count={3} label="Loading the people" />
	{:else}
		<ul class="rows">
			{#each people.items as p, index (p.id)}
				<li class="row fs-deal" style="--beat: {beat(index)}">
					<div class="person">
						<p class="name">
							{p.display_name}
							<span class="muted at">{p.username}</span>
							{#if p.is_admin}<span class="muted note">· Administrator</span>{/if}
						</p>
						<button
							class="fs-btn fs-btn--ghost fs-btn--compact"
							aria-expanded={openFor === p.id}
							onclick={() => toggle(p)}
						>
							{openFor === p.id ? 'Hide libraries' : 'Libraries'}
						</button>
					</div>

					{#if openFor === p.id}
						<div class="grants fs-stack">
							{#if grantsError}
								<p class="fs-form-error" role="alert">{grantsError}</p>
							{/if}
							{#if grantsLoading && grants.length === 0}
								<GhostRows count={2} label="Loading their libraries" />
							{:else if grants.length === 0 && !grantsError}
								<p class="muted note">There are no libraries yet.</p>
							{:else}
								{#each grants as l (l.id)}
									<LibraryGrant
										access={l.granted ? l.can_manage : null}
										label="{p.display_name}'s access to {l.name}"
										onchange={(next) => grant(p.id, l.id, next)}
									>
										{l.name}
									</LibraryGrant>
								{/each}
							{/if}
						</div>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>

<style>
	h2 {
		font-size: var(--fs-size-h3);
		margin: 0 0 var(--fs-space-2);
	}
	.lede {
		max-width: var(--fs-layout-prose);
	}
	.rows {
		list-style: none;
		margin: 0;
		padding: 0;
	}
	.row {
		padding: var(--fs-space-3) 0;
		border-top: var(--fs-border);
	}
	.row:first-child {
		border-top: none;
	}
	.person {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--fs-space-4);
		flex-wrap: wrap;
	}
	.name {
		margin: 0;
	}
	.at,
	.note {
		font-size: var(--fs-size-body-sm);
	}
	.note {
		margin: 0;
	}
	.grants {
		margin-top: var(--fs-space-3);
		padding-left: var(--fs-space-4);
		border-left: var(--fs-border);
	}
</style>

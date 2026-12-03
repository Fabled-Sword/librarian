<script lang="ts">
	import EmptyState from '#lib/EmptyState.svelte';
	import { when } from '#lib/format.ts';
	import GhostRows from '#lib/GhostRows.svelte';
	import { beat } from '#lib/stagger.ts';
	import { api, messageFor, type Page } from '#lib/api.ts';
	import { Resource } from '#lib/resource.svelte.ts';
	import ShownOnce from './ShownOnce.svelte';
	import LibraryGrant from './LibraryGrant.svelte';
	import type { Library } from './types';

	// What an invite grants: whoever registers with it sees each library, and
	// manages it when can_manage is set.
	type InviteLibrary = { id: string; name?: string; can_manage: boolean };

	type Invite = {
		id: string;
		email?: string;
		note?: string;
		created_at: string;
		expires_at: string;
		created_by?: string;
		libraries: InviteLibrary[];
	};

	const invites = new Resource<Invite>(
		() => api.get<Page<Invite>>('/api/invites'),
		'Could not load the pending invites.'
	);
	const libraries = new Resource<Library>(
		() => api.get<Page<Library>>('/api/libraries'),
		'Could not load the libraries to grant.'
	);
	void libraries.reload();

	let email = $state('');
	let note = $state('');
	// The libraries the new invite grants, by id: null (or absent) for not
	// granted, false to see it, true to manage it too.
	let grants = $state<Record<string, boolean | null>>({});
	let busy = $state(false);
	let error = $state('');

	// The freshly minted link. Held here and NOWHERE else — the server stores
	// only a hash, so this is the one and only time the token exists in a form
	// anyone can use.
	let freshURL = $state('');
	let freshEmailed = $state(false);
	// Why an invite with an address was not sent, when it was not.
	let freshNotEmailed = $state('');

	$effect(() => {
		invites.reload();
	});

	async function create(event: SubmitEvent) {
		event.preventDefault();
		if (busy) return;
		busy = true;
		error = '';
		try {
			const res = await api.post<{ url: string; emailed: boolean; not_emailed?: string }>(
				'/api/invites',
				{
					email,
					note,
					libraries: Object.entries(grants)
						.filter(([, access]) => access !== null)
						.map(([id, access]) => ({ id, can_manage: access === true }))
				}
			);
			freshURL = res.url;
			freshEmailed = res.emailed;
			freshNotEmailed = res.not_emailed ?? '';
			email = '';
			note = '';
			grants = {};
			await invites.reload();
		} catch (err) {
			error = messageFor(err, 'Could not create the invite.');
		} finally {
			busy = false;
		}
	}

	/** What a pending invite grants, in one line. */
	function granting(invite: Invite): string {
		const libraries = invite.libraries ?? [];
		if (libraries.length === 0) return 'grants no library';
		const names = libraries.map((l) => (l.can_manage ? `${l.name} (manages)` : l.name));
		return `grants ${names.join(', ')}`;
	}

	async function revoke(invite: Invite) {
		error = '';
		try {
			await api.del(`/api/invites/${invite.id}`);
			await invites.reload();
		} catch (err) {
			error = messageFor(err, 'Could not revoke the invite.');
		}
	}
</script>

<section class="fs-stack fs-stack--4">
	<h2>Invites</h2>
	<p class="muted">
		Registration is closed. A new person needs an invite link, which works once and then expires.
	</p>

	{#if error}
		<p class="fs-form-error" role="alert">{error}</p>
	{/if}

	<form class="fs-card create" onsubmit={create}>
		<div class="fs-field">
			<label for="inv-email">Email (optional)</label>
			<input id="inv-email" class="fs-input" type="email" bind:value={email} />
			<span class="muted">
				If email is set up, the invite is sent here. If not, it is just a note to yourself — you
				send the link below.
			</span>
		</div>
		<div class="fs-field">
			<label for="inv-note">Note (optional)</label>
			<input id="inv-note" class="fs-input" bind:value={note} placeholder="For Sam" />
		</div>
		<fieldset class="libraries fs-stack fs-stack--2">
			<legend>Libraries they will see</legend>
			{#if libraries.error}
				<p class="fs-form-error" role="alert">{libraries.error}</p>
			{:else if libraries.loading}
				<GhostRows count={2} label="Loading the libraries" />
			{:else if libraries.isEmpty}
				<p class="muted">There are no libraries yet. Access can be granted later, under People.</p>
			{:else}
				{#each libraries.items as l (l.id)}
					<LibraryGrant
						access={grants[l.id] ?? null}
						label="The invite's access to {l.name}"
						onchange={(next) => (grants[l.id] = next)}
					>
						{l.name}
					</LibraryGrant>
				{/each}
			{/if}
		</fieldset>
		<button class="fs-btn" type="submit" disabled={busy}>
			{busy ? 'Creating…' : 'Create invite'}
		</button>
	</form>

	{#if freshURL}
		<ShownOnce value={freshURL} label="The invite link" ondone={() => (freshURL = '')}>
			{#if freshEmailed}
				<strong>Queued for delivery.</strong>
			{:else if freshNotEmailed}
				<strong>{freshNotEmailed}</strong>
			{/if}
			<strong>Keep this link.</strong> It is shown once and cannot be retrieved again — the server
			keeps only a hash of it.
			{#if freshEmailed}
				Delivery can still fail after being queued, so hold on to it until the Email tab says it
				arrived.
			{:else}
				If you lose it, revoke the invite and make another.
			{/if}
		</ShownOnce>
	{/if}

	{#if invites.loading}
		<GhostRows count={3} label="Loading the invitations" />
	{:else if invites.error}
		<p class="fs-form-error" role="alert">{invites.error}</p>
	{:else if invites.isEmpty}
		<EmptyState compact>No invites are waiting to be used.</EmptyState>
	{:else}
		<ul class="fs-list">
			{#each invites.items as invite, index (invite.id)}
				<li class="fs-card fs-deal" style="--beat: {beat(index)}">
					<div class="fs-list-row">
						<div>
							<span class="fs-name">{invite.note || invite.email || 'Unlabelled invite'}</span>
							<span class="muted">
								{granting(invite)} · expires {when(invite.expires_at)}
								{#if invite.created_by}· from {invite.created_by}{/if}
							</span>
						</div>
						<button class="fs-btn fs-btn--ghost fs-btn--compact" onclick={() => revoke(invite)}>
							Revoke
						</button>
					</div>
				</li>
			{/each}
		</ul>
	{/if}
</section>

<style>
	.create {
		display: flex;
		gap: var(--fs-space-4);
		align-items: flex-start;
		flex-wrap: wrap;
	}
	.create .fs-field {
		flex: 1 1 14rem;
	}
	.create button {
		align-self: center;
	}
	.libraries {
		flex: 1 1 100%;
		margin: 0;
		padding: 0;
		border: none;
		min-width: 0;
	}
	.libraries legend {
		padding: 0;
		margin-bottom: var(--fs-space-2);
	}
</style>

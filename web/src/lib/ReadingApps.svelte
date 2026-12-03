<script lang="ts">
	import EmptyState from '#lib/EmptyState.svelte';
	import RevokeToken from '#lib/RevokeToken.svelte';
	import ShownOnce from '#lib/settings/ShownOnce.svelte';
	import { ApiTokens } from '#lib/apitokens.svelte.ts';
	import { day } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';

	// READING APPS: an e-reader app such as KOReader, Moon+ Reader or Thorium
	// browses your ebooks through the server's OPDS catalogue. It signs in with
	// your username and a read-only token as the password, never your account
	// password, so a lost device is shut out by revoking its token, here.
	const keep = new ApiTokens();
	const tokens = keep.list;
	let name = $state('');

	const address =
		typeof window === 'undefined' ? '/api/opds' : `${window.location.origin}/api/opds`;

	$effect(() => {
		tokens.reload();
	});

	// Every live read-only token works as a reading app's password.
	const usable = $derived(tokens.items.filter((t) => t.scope === 'read' && !t.revoked_at));

	async function create(e: Event) {
		e.preventDefault();
		// No expiry: a token on an e-reader should not stop working one day
		// unannounced. Revoking it is how it ends.
		if (await keep.create(name, 'read', 0, 'Could not make that token.')) name = '';
	}
</script>

<section class="fs-stack fs-card" aria-labelledby="reading-apps">
	<h2 id="reading-apps" class="fs-name">Reading apps</h2>
	<p>
		An e-reader app that speaks OPDS — KOReader, Moon+ Reader, Thorium and others — can browse and
		download your ebooks. Add a catalogue in the app with this address, your username, and a token
		from here as the password.
	</p>
	<dl>
		<dt class="muted">Address</dt>
		<dd><code>{address}</code></dd>
		<dt class="muted">Username</dt>
		<dd><code>{session.user?.username ?? ''}</code></dd>
	</dl>

	{#if keep.error || tokens.error}
		<p class="fs-form-error" role="alert">{keep.error || tokens.error}</p>
	{/if}

	{#if keep.issued?.token}
		<ShownOnce value={keep.issued.token} label="The password" ondone={() => (keep.issued = null)}>
			<strong>Copy “{keep.issued.name}” now and paste it into the app as the password.</strong> This is
			the only time it will be shown.
		</ShownOnce>
	{/if}

	<form onsubmit={create}>
		<div class="fs-field">
			<label for="reading-app-name">Which app or device</label>
			<input
				id="reading-app-name"
				class="fs-input"
				bind:value={name}
				maxlength="60"
				placeholder="KOReader on my e-reader"
				required
			/>
		</div>
		<button class="fs-btn" disabled={keep.creating || !name.trim()}>
			{keep.creating ? 'Making…' : 'Make a password'}
		</button>
	</form>

	{#if tokens.loading}
		<!-- nothing yet: the list is short, and a placeholder would only flash -->
	{:else if usable.length === 0}
		<EmptyState compact>No reading app has a password yet.</EmptyState>
	{:else}
		<ul>
			{#each usable as t (t.id)}
				<li>
					<div>
						<strong>{t.name}</strong>
						<span class="muted"
							>Made {day(t.created_at) || '—'} · Last used {day(t.last_used_at) || 'never'}</span
						>
					</div>
					<RevokeToken {keep} token={t}>
						Revoke <strong>{t.name}</strong>? Any app using it is signed out at once.
					</RevokeToken>
				</li>
			{/each}
		</ul>
	{/if}
</section>

<style>
	h2,
	p {
		margin: 0;
	}
	dl {
		display: grid;
		grid-template-columns: auto 1fr;
		gap: var(--fs-space-1) var(--fs-space-3);
		margin: 0;
	}
	dd {
		margin: 0;
	}
	code {
		overflow-wrap: anywhere;
	}
	form {
		display: flex;
		flex-wrap: wrap;
		align-items: flex-end;
		gap: var(--fs-space-3);
	}
	ul {
		margin: 0;
		padding: 0;
		list-style: none;
	}
	li {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: var(--fs-space-2) var(--fs-space-3);
		padding: var(--fs-space-2) 0;
		border-bottom: var(--fs-border);
	}
	li > div {
		display: flex;
		flex-direction: column;
	}
</style>

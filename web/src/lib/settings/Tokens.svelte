<script lang="ts">
	import EmptyState from '#lib/EmptyState.svelte';
	import StatusChip from '#lib/StatusChip.svelte';
	import { day } from '#lib/format.ts';
	import GhostRows from '#lib/GhostRows.svelte';
	import ScrollRegion from '#lib/ScrollRegion.svelte';
	import Notice from '#lib/Notice.svelte';
	import { beat } from '#lib/stagger.ts';
	import { ApiTokens } from '#lib/apitokens.svelte.ts';
	import RevokeToken from '#lib/RevokeToken.svelte';
	import ShownOnce from './ShownOnce.svelte';

	const keep = new ApiTokens();
	const tokens = keep.list;

	let name = $state('');
	let scope = $state<'read' | 'full'>('read');
	let days = $state(30);

	$effect(() => {
		tokens.reload();
	});

	async function create(e: Event) {
		e.preventDefault();
		if (await keep.create(name, scope, days, 'Could not create that token.')) name = '';
	}

	const live = $derived(tokens.items.filter((t) => !t.revoked_at));
	const dead = $derived(tokens.items.filter((t) => t.revoked_at));
</script>

<section>
	<h2>API tokens</h2>
	<p class="muted">
		For a client that is not a browser — the Android app, a script, or someone helping you diagnose
		a problem. A token authenticates as you.
	</p>

	{#if keep.error || tokens.error}
		<p class="fs-form-error" role="alert">{keep.error || tokens.error}</p>
	{/if}

	{#if keep.issued?.token}
		<!-- SHOWN ONCE, and said so. The server keeps a hash, so this value
		     cannot be recovered — a panel that looked like a field you could
		     come back to would be a promise the database cannot keep. -->
		<div class="once">
			<ShownOnce value={keep.issued.token} label="The token" ondone={() => (keep.issued = null)}>
				<strong>Copy “{keep.issued.name}” now.</strong> This is the only time it will be shown. Close
				this panel and it is gone.
			</ShownOnce>
		</div>
	{/if}

	<form onsubmit={create}>
		<div class="fs-field">
			<label for="token-name">Name</label>
			<input
				id="token-name"
				class="fs-input"
				bind:value={name}
				maxlength="60"
				placeholder="Android phone"
				required
			/>
		</div>
		<div class="fs-field">
			<label for="token-scope">Access</label>
			<select id="token-scope" class="fs-input" bind:value={scope}>
				<!-- Read first, and the default. The safe option should be the
				     one you get by not thinking about it. -->
				<option value="read">Read only</option>
				<option value="full">Full access</option>
			</select>
		</div>
		<div class="fs-field">
			<label for="token-days">Expires in</label>
			<select id="token-days" class="fs-input" bind:value={days}>
				<option value={7}>7 days</option>
				<option value={30}>30 days</option>
				<option value={365}>1 year</option>
				<option value={0}>Never</option>
			</select>
		</div>
		<button class="fs-btn" disabled={keep.creating || !name.trim()}>
			{keep.creating ? 'Creating…' : 'Create token'}
		</button>
	</form>

	{#if scope === 'full'}
		<!-- Stated at the moment of choosing, not in documentation nobody
		     opens. A full token can do anything its owner can. -->
		<Notice tone="warn">
			A full-access token can change and delete anything you can. Prefer read-only unless something
			genuinely needs to write.
		</Notice>
	{/if}

	{#if tokens.loading}
		<GhostRows count={3} label="Loading the tokens" />
	{:else if live.length === 0}
		<EmptyState compact>No active tokens.</EmptyState>
	{:else}
		<ul class="list">
			{#each live as t, index (t.id)}
				<li class="fs-deal" style="--beat: {beat(index)}">
					<div class="what">
						<strong>{t.name}</strong>
						<StatusChip tone={t.scope === 'full' ? 'accent' : 'neutral'}>
							{t.scope === 'full' ? 'Full access' : 'Read only'}
						</StatusChip>
					</div>
					<div class="muted">
						Created {day(t.created_at) || '—'} · Last used {day(t.last_used_at) || '—'}
						{#if t.expires_at}· Expires {day(t.expires_at) || '—'}{/if}
					</div>
					<RevokeToken {keep} token={t}>
						Revoke <strong>{t.name}</strong>? Anything using it stops working immediately.
					</RevokeToken>
				</li>
			{/each}
		</ul>
	{/if}

	{#if dead.length > 0}
		<!-- Kept visible rather than deleted. "Was this revoked, and when?" is a
		     question worth being able to answer after the fact. -->
		<h3>Revoked</h3>
		<ScrollRegion label="Revoked tokens">
			<ul class="list dead">
				{#each dead as t, index (t.id)}
					<li class="fs-deal" style="--beat: {beat(index)}">
						<div class="what"><strong>{t.name}</strong></div>
						<div class="muted">Revoked {day(t.revoked_at) || '—'}</div>
					</li>
				{/each}
			</ul>
		</ScrollRegion>
	{/if}
</section>

<style>
	h2 {
		margin: 0 0 var(--fs-space-2);
	}
	h3 {
		margin: var(--fs-space-4) 0 var(--fs-space-2);
		font-family: var(--fs-font-display);
	}

	.once {
		margin: var(--fs-space-4) 0;
	}
	form {
		display: flex;
		flex-wrap: wrap;
		align-items: flex-end;
		gap: var(--fs-space-3);
		margin: var(--fs-space-4) 0;
	}

	.list {
		margin: 0;
		padding: 0;
		list-style: none;
	}
	.list li {
		display: grid;
		grid-template-columns: 1fr auto;
		gap: var(--fs-space-1) var(--fs-space-3);
		align-items: center;
		padding: var(--fs-space-3) 0;
		border-bottom: var(--fs-border);
	}
	/* RevokeToken draws the button, so it is not this file's to scope; it
	   is still the row's direct child. */
	.list li > :global(button) {
		grid-row: span 2;
	}
	.dead li {
		opacity: 0.6;
	}
	.what {
		display: flex;
		align-items: baseline;
		gap: var(--fs-space-2);
	}
</style>

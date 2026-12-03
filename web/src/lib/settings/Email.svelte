<script lang="ts">
	import GhostRows from '#lib/GhostRows.svelte';
	import { when } from '#lib/format.ts';
	import ScrollRegion from '#lib/ScrollRegion.svelte';
	import EmptyState from '#lib/EmptyState.svelte';
	import StatusChip from '#lib/StatusChip.svelte';
	import { beat } from '#lib/stagger.ts';
	import { api, fieldsOf, messageFor, type Page } from '#lib/api.ts';
	import { Resource } from '#lib/resource.svelte.ts';
	import SettingField from './SettingField.svelte';
	import type { Setting } from './types';

	type Delivery = {
		id: string;
		to_address: string;
		kind: string;
		status: string;
		attempts: number;
		last_error?: string;
		created_at: string;
		completed_at?: string;
	};

	const settings = new Resource<Setting>(
		() => api.get<Page<Setting>>('/api/settings'),
		'Could not load the email settings.'
	);
	const deliveries = new Resource<Delivery>(
		() => api.get<Page<Delivery>>('/api/email/deliveries'),
		'Could not load the delivery log.'
	);

	let configured = $state(false);
	let testTo = $state('');
	let testing = $state(false);
	let testError = $state('');
	let testSent = $state(false);
	let error = $state('');

	const emailSettings = $derived(settings.items.filter((s) => s.key.startsWith('email.')));
	// An emailed invite links to the public address and nowhere else,
	// so without one, mail that is set up still sends no invites.
	const hasPublicURL = $derived(
		settings.items.some((s) => s.key === 'network.public_url' && s.has_value)
	);

	$effect(() => {
		settings.reload();
		deliveries.reload();
		refreshStatus();
	});

	async function refreshStatus() {
		try {
			const st = await api.get<{ configured: boolean }>('/api/email/status');
			configured = st.configured;
		} catch {
			// Not worth surfacing on its own — the settings list below is the
			// thing the operator came here to see, and it loads separately.
			configured = false;
		}
	}

	async function saved() {
		await refreshStatus();
	}

	async function sendTest(event: SubmitEvent) {
		event.preventDefault();
		if (testing) return;
		testing = true;
		testError = '';
		testSent = false;
		try {
			await api.post('/api/email/test', { to: testTo });
			testSent = true;
			await deliveries.reload();
		} catch (err) {
			// The server sends the CLASSIFIED reason as a field error — "the
			// server rejected the username or password", not "sending failed".
			// Show it as-is; it was written for whoever has to fix this.
			testError = fieldsOf(err)?.to || messageFor(err, 'Could not send the test.');
			await deliveries.reload();
		} finally {
			testing = false;
		}
	}
</script>

<section class="fs-stack fs-stack--4">
	<h2>Email</h2>
	<p class="muted">
		Optional. Invites work without it — you create one and copy the link. Setting this up just means
		the link can be sent for you.
	</p>

	<!-- NOT an error state. Nothing here is configured on a fresh install and
	     the product works perfectly, so this reads as a fact rather than a
	     problem to fix. -->
	<p class="status" class:on={configured}>
		{!configured
			? 'Not set up. Invites still work; you copy the link.'
			: hasPublicURL
				? 'Configured — invites with an address will be emailed.'
				: "Configured, but invites are not emailed until this server's public address is known. It fills itself in when an admin opens this site at its public https address, or set it under People → Behind a proxy."}
	</p>

	{#if error}
		<p class="fs-form-error" role="alert">{error}</p>
	{/if}

	{#if settings.loading}
		<GhostRows count={3} label="Loading the email settings" />
	{:else if settings.error}
		<p class="fs-form-error" role="alert">{settings.error}</p>
	{:else}
		<div class="fs-card fields">
			{#each emailSettings as s (s.key)}
				<SettingField
					setting={s}
					onsaved={saved}
					onerror={(m) => (error = m)}
					reload={() => settings.reload()}
				/>
			{/each}
		</div>
	{/if}

	<form class="fs-card test" onsubmit={sendTest}>
		<div class="fs-field">
			<label for="test-to">Send a test to</label>
			<input
				id="test-to"
				class="fs-input"
				type="email"
				bind:value={testTo}
				placeholder="you@example.com"
				required
			/>
			{#if testError}
				<span class="fs-field-error">{testError}</span>
			{:else if testSent}
				<span class="sent fs-tone--ok"
					>Sent. If it does not arrive, check the spam folder before changing anything.</span
				>
			{:else}
				<span class="muted"
					>Save your changes first — the test uses what is stored, not what is typed above.</span
				>
			{/if}
		</div>
		<button class="fs-btn" type="submit" disabled={testing || !configured}>
			{testing ? 'Sending…' : 'Send test'}
		</button>
	</form>

	<h3>Recent deliveries</h3>
	{#if deliveries.loading}
		<GhostRows count={3} label="Loading the recent deliveries" />
	{:else if deliveries.error}
		<p class="fs-form-error" role="alert">{deliveries.error}</p>
	{:else if deliveries.isEmpty}
		<EmptyState compact>Nothing sent yet.</EmptyState>
	{:else}
		<ScrollRegion label="Recent deliveries">
			<ul class="fs-list">
				{#each deliveries.items as d, index (d.id)}
					<li class="fs-card fs-deal" style="--beat: {beat(index)}">
						<div class="fs-list-row">
							<div class="fs-list-what">
								<span class="fs-name">{d.to_address}</span>
								<span class="muted">
									{d.kind === 'invite' ? 'invite' : 'test'} · {when(d.created_at)}
									{#if d.attempts > 1}· {d.attempts} attempts{/if}
								</span>
							</div>
							<StatusChip
								tone={d.status === 'sent' ? 'ok' : d.status === 'failed' ? 'error' : 'neutral'}
								>{d.status}</StatusChip
							>
						</div>
						{#if d.last_error}
							<!-- The whole reason the outbox stores a classified message
							     rather than a wrapped error. -->
							<p class="fs-field-error why">{d.last_error}</p>
						{/if}
					</li>
				{/each}
			</ul>
		</ScrollRegion>
	{/if}
</section>

<style>
	h3 {
		margin: var(--fs-space-4) 0 0;
	}
	.status {
		margin: 0;
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-tertiary);
	}
	.status.on {
		color: var(--fs-success-fg);
	}
	.fields {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-5);
	}
	.test {
		display: flex;
		gap: var(--fs-space-4);
		align-items: flex-start;
		flex-wrap: wrap;
	}
	.test .fs-field {
		flex: 1 1 18rem;
	}
	.test button {
		align-self: center;
	}
	.sent {
		font-size: var(--fs-size-body-sm);
	}
	.why {
		margin: var(--fs-space-3) 0 0;
	}
</style>

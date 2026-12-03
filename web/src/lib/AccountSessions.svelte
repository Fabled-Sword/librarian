<script lang="ts">
	import StatusChip from '#lib/StatusChip.svelte';
	import { api, messageFor, type Page } from '#lib/api.ts';
	import { ago, count } from '#lib/format.ts';
	import { Resource } from '#lib/resource.svelte.ts';
	import { deviceName, whereLine, type SignedIn } from '#lib/sessions.ts';

	// WHERE YOU ARE SIGNED IN. A lost phone, or a browser left signed
	// in somewhere, is ended from here; so is everything but this one at once.
	// The phone app's session is one of these. API tokens are separate, under
	// Settings.
	const sessions = new Resource<SignedIn>(
		() => api.get<Page<SignedIn>>('/api/sessions'),
		'Could not load where you are signed in.'
	);
	let error = $state('');
	let said = $state('');
	let busy = $state(false);

	$effect(() => {
		sessions.reload();
	});

	const others = $derived(sessions.items.filter((s) => !s.current).length);

	async function end(s: SignedIn) {
		error = '';
		said = '';
		try {
			await api.del(`/api/sessions/${s.id}`);
			said = `${deviceName(s.user_agent)} is signed out.`;
			await sessions.reload();
		} catch (err) {
			error = messageFor(err, 'Could not sign that session out.');
		}
	}

	async function endOthers() {
		busy = true;
		error = '';
		said = '';
		try {
			const res = await api.post<{ ended: number }>('/api/sessions/end-others', {});
			said = `Signed out of ${count(res.ended, 'other session')}.`;
			await sessions.reload();
		} catch (err) {
			error = messageFor(err, 'Could not sign out everywhere else.');
		} finally {
			busy = false;
		}
	}
</script>

<section class="fs-stack fs-card" aria-labelledby="sessions-title">
	<h2 id="sessions-title" class="fs-name">Where you're signed in</h2>
	{#if sessions.error}
		<p class="fs-form-error" role="alert">{sessions.error}</p>
	{:else if !sessions.loading}
		<ul class="fs-list">
			{#each sessions.items as s (s.id)}
				<li class="fs-list-row">
					<div class="fs-list-what">
						<span>
							{deviceName(s.user_agent)}
							{#if s.current}<StatusChip tone="ok">This one</StatusChip>{/if}
						</span>
						<span class="fs-facts muted">
							<span>{whereLine(s)}</span>
							<span>last used {ago(s.last_seen_at)}</span>
						</span>
					</div>
					{#if !s.current}
						<button
							class="fs-btn fs-btn--ghost fs-btn--compact"
							onclick={() => end(s)}
							aria-label="Sign out {deviceName(s.user_agent)}, {whereLine(s)}"
						>
							Sign out
						</button>
					{/if}
				</li>
			{/each}
		</ul>
		{#if error}
			<p class="fs-form-error" role="alert">{error}</p>
		{:else if said}
			<p class="muted" role="status">{said}</p>
		{/if}
		{#if others > 0}
			<div class="fs-actions">
				<button class="fs-btn fs-btn--ghost" disabled={busy} onclick={endOthers}>
					Sign out everywhere else
				</button>
			</div>
		{/if}
	{/if}
</section>

<style>
	h2,
	p {
		margin: 0;
	}
</style>

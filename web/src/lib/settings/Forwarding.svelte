<script lang="ts">
	import { api, messageFor } from '#lib/api.ts';
	import { forwardingWarning, type Forwarding } from './forwarding';

	// THE CHECK BESIDE THE HOP COUNT. A wrong count is silent until it
	// matters: too low and one guesser's block shuts everybody out, too high
	// and anyone can claim any address. The admin's own request shows which,
	// so it is read again whenever the count is saved.
	let { hops }: { hops: string } = $props();

	let seen = $state<Forwarding | null>(null);
	let error = $state('');

	async function load() {
		error = '';
		try {
			seen = await api.get<Forwarding>('/api/settings/forwarding');
		} catch (err) {
			error = messageFor(err, 'Could not read where your request came from.');
		}
	}

	$effect(() => {
		void hops;
		void load();
	});

	const warning = $derived(seen ? forwardingWarning(seen) : '');
</script>

<div class="check">
	{#if error}
		<p class="fs-form-error">{error}</p>
	{:else if seen}
		<p>
			The server sees you at <strong>{seen.address}</strong>{seen.https ? ', over HTTPS' : ''}. It
			should be your own address; if it is not, the number above is wrong.
		</p>
		{#if warning}
			<p class="fs-form-error" role="alert">{warning}</p>
		{/if}
		<p class="fs-facts muted">
			<span>Connection from {seen.peer}</span>
			{#if seen.forwarded_for.length > 0}
				<span>Forwarded for {seen.forwarded_for.join(', ')}</span>
			{/if}
		</p>
	{/if}
</div>

<style>
	.check {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
		padding: var(--fs-space-3);
	}
	p {
		margin: 0;
	}
</style>

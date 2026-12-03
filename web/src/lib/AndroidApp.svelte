<script lang="ts">
	import { onMount } from 'svelte';
	import { api, ApiError, messageFor } from '#lib/api.ts';
	import { fileSize } from '#lib/format.ts';

	// The Android app this server offers, and how a phone gets it the
	// first time. After that the app updates itself from here. A server built
	// without the app answers no_client_apk, and then this card does not
	// appear at all.
	type ClientVersion = {
		version: string;
		code: number;
		channel: string;
		apk_url: string;
		size_bytes: number;
	};

	let client = $state<ClientVersion | null>(null);
	let error = $state('');
	const address = typeof window === 'undefined' ? '' : window.location.origin;

	onMount(async () => {
		try {
			client = await api.get<ClientVersion>('/api/client/version');
		} catch (err) {
			if (err instanceof ApiError && err.code === 'no_client_apk') return;
			error = messageFor(err, 'Could not read which Android app this server offers.');
		}
	});
</script>

{#if client || error}
	<section class="fs-stack fs-card" aria-labelledby="android-app">
		<h2 id="android-app" class="fs-name">The Android app</h2>
		{#if error}
			<p class="fs-form-error" role="alert">{error}</p>
		{:else if client}
			<p class="muted">
				Version {client.version}{client.channel === 'dev' ? ' (test build)' : ''} · {fileSize(
					client.size_bytes
				)}
			</p>
			<p>
				Open the download on your phone and install it. Android asks once to allow installs from
				your browser. Sign in with this server's address, <code>{address}</code>, and your own
				account. From then on the app updates itself from here.
			</p>
			<div class="fs-actions">
				<a class="fs-btn" href={client.apk_url} download>Download the app</a>
			</div>
		{/if}
	</section>
{/if}

<style>
	h2,
	p {
		margin: 0;
	}
	code {
		overflow-wrap: anywhere;
	}
</style>

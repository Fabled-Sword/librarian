<script lang="ts">
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import Reader from '#lib/reader/Reader.svelte';
	import { awaitHost, type Bridge } from '#lib/reader/bridge.ts';
	import type { BookSource } from '#lib/reader/engine.ts';

	// ?embed: the reader hosted by another app
	// (docs/reader-bridge.md). It waits for the host to hand it a port, then
	// reads through it; opened here directly, it says so.
	const hosted = page.url.searchParams.has('embed');
	let host = $state.raw<{ bridge: Bridge; source?: BookSource; curl?: boolean } | null>(null);
	let hostError = $state('');

	onMount(() => {
		if (!hosted) return;
		let gone = false;
		awaitHost()
			.then((h) => {
				if (gone) h.bridge.close();
				else host = h;
			})
			.catch((err: Error) => (hostError = err.message));
		return () => {
			gone = true;
			host?.bridge.close();
		};
	});
</script>

<svelte:head><title>Reading · Fabled Librarian</title></svelte:head>

<!-- Keyed: a link from one book's reader to another's is a new book, not the
     same reader moved. -->
{#key page.params.id}
	{#if !hosted}
		<Reader bookID={page.params.id ?? ''} />
	{:else if host}
		<Reader
			bookID={page.params.id ?? ''}
			bridge={host.bridge}
			source={host.source}
			curl={host.curl}
		/>
	{:else if hostError}
		<p class="fs-form-error hosted" role="alert">{hostError}</p>
	{:else}
		<p class="muted hosted" aria-busy="true">Waiting for the app…</p>
	{/if}
{/key}

<style>
	.hosted {
		padding: var(--fs-layout-page-pad);
	}
</style>

<script lang="ts">
	import { api, type Page } from '#lib/api.ts';
	import { Resource } from '#lib/resource.svelte.ts';
	import EmptyState from '#lib/EmptyState.svelte';
	import GhostRows from '#lib/GhostRows.svelte';
	import type { Library } from './types';
	import { ScanTracker, summarise, type Scan } from './scans.svelte';
	import { ago } from '#lib/format.ts';

	// SCANS, ONE LINE A LIBRARY: when each was
	// last read and the press that reads it again. The folders, their errors
	// and a full rescan stay with the library on the Libraries section; this
	// is the answer to "is the shelf up to date", where the other checks of
	// the shelf's health are.

	const scans = new ScanTracker();
	const libraries = new Resource<Library>(
		() => api.get<Page<Library>>('/api/libraries'),
		'Could not load the libraries.'
	);

	$effect(() => {
		void scans.watch();
		void libraries.reload();
		return () => scans.stop();
	});

	/**
	 * What a library's line says: a running scan of any of its folders first,
	 * since that is what is happening now; otherwise the most recent one.
	 */
	function latest(libraryID: string): Scan | undefined {
		const mine = Object.values(scans.byRoot).filter((s) => s.library_id === libraryID);
		return (
			mine.find((s) => s.state === 'running') ??
			mine.sort((a, b) =>
				(b.finished_at ?? b.started_at).localeCompare(a.finished_at ?? a.started_at)
			)[0]
		);
	}
</script>

<div class="fs-stack fs-stack--2">
	{#if libraries.loading}
		<GhostRows count={2} label="Loading the libraries" />
	{:else if libraries.error}
		<p class="fs-form-error" role="alert">{libraries.error}</p>
	{:else if libraries.isEmpty}
		<EmptyState compact>No libraries yet.</EmptyState>
	{:else}
		<ul class="fs-list">
			{#each libraries.items as library (library.id)}
				{@const scan = latest(library.id)}
				<li class="fs-list-row row">
					<span class="fs-name">{library.name}</span>
					<span class="what muted">
						{#if scan?.state === 'running'}
							<span class="fs-working" aria-hidden="true">●</span> {summarise(scan)}
						{:else if scan?.state === 'failed'}
							The last scan failed {ago(scan.finished_at)}.
						{:else if scan}
							Last read {ago(scan.finished_at ?? scan.started_at)}.
						{:else}
							Never scanned.
						{/if}
					</span>
					<button
						class="fs-btn fs-btn--ghost fs-btn--compact"
						disabled={scans.busy[library.id] || scan?.state === 'running'}
						onclick={() => scans.startLibrary(library.id)}
					>
						{scans.busy[library.id] ? 'Starting…' : 'Scan now'}
					</button>
				</li>
			{/each}
		</ul>
	{/if}
	{#if scans.error}
		<p class="fs-form-error" role="alert">{scans.error}</p>
	{/if}
</div>

<style>
	.row {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--fs-space-2) var(--fs-space-3);
	}
	.what {
		flex: 1 1 14rem;
	}
</style>

<script lang="ts">
	import AutoLoad from '#lib/AutoLoad.svelte';
	import BookRow from '#lib/BookRow.svelte';
	import { count, when } from '#lib/format.ts';
	import EmptyState from '#lib/EmptyState.svelte';
	import GhostRows from '#lib/GhostRows.svelte';
	import Notice from '#lib/Notice.svelte';
	import PathText from '#lib/PathText.svelte';
	import StatusChip from '#lib/StatusChip.svelte';
	import { beat } from '#lib/stagger.ts';
	import { Log, OCCASION, logBookHref } from './log.svelte';

	// SETTINGS → LOG: every book earlier versions of Librarian moved, newest
	// first, each leading with its book and linking to it. Nothing is added to
	// it any more; the daily tidy clears it with the rest of the history.

	const log = new Log();
	void log.load();
</script>

<section class="fs-stack log">
	<header class="fs-stack">
		<h2>Log</h2>
		<p class="muted">
			Books earlier versions of Fabled Librarian moved into its own layout, newest first. It no
			longer moves files, and the daily tidy clears these entries with the rest of its history.
		</p>
	</header>

	{#if log.loading}
		<GhostRows count={3} label="Loading the log" />
	{:else if log.error}
		<Notice tone="error" role="alert">
			{log.error}
			{#snippet action()}
				<button class="fs-btn fs-btn--ghost" onclick={() => log.load()}>Try again</button>
			{/snippet}
		</Notice>
	{:else if log.rows.length === 0}
		<!-- The tab shows only while the log has entries, so an empty one is the
		     daily tidy having cleared the last of them since the page opened. -->
		<EmptyState compact>The daily tidy has cleared the last of these entries.</EmptyState>
	{:else}
		<ul class="fs-list">
			{#each log.rows as row, index (`${row.kind}:${row.key}`)}
				{@const href = logBookHref(row.book)}
				<BookRow
					title={href ? row.book?.title || row.name : row.name || 'an unnamed book'}
					href={href || undefined}
					beat={beat(index)}
				>
					{#snippet facts()}
						<StatusChip tone="ok">Filed</StatusChip>
						<span>{OCCASION[row.occasion ?? ''] ?? 'Filed'}</span>
						{#if row.author}<span>{row.author}</span>{/if}
						{#if row.renamed}<span>{count(row.renamed, 'file')} renamed</span>{/if}
						{#if row.gathered}<span>{count(row.gathered, 'file')} gathered</span>{/if}
						<span>{when(row.at)}</span>
					{/snippet}

					{#if row.from && row.to}
						<dl class="fs-paths">
							{#if row.from !== row.to}
								<dt>From</dt>
								<dd><PathText path={row.from} /></dd>
								<dt>To</dt>
								<dd><PathText path={row.to} /></dd>
							{:else}
								<dt>In</dt>
								<dd><PathText path={row.to} /></dd>
							{/if}
						</dl>
					{/if}
				</BookRow>
			{/each}
		</ul>
		<AutoLoad list={log} what="more of the log" />
	{/if}
</section>

<style>
	.log {
		gap: var(--fs-space-4);
	}
</style>

<script lang="ts">
	import EmptyState from '#lib/EmptyState.svelte';
	import PageHeader from '#lib/PageHeader.svelte';
	import AutoLoad from '#lib/AutoLoad.svelte';
	import BookRow from '#lib/BookRow.svelte';
	import GhostRows from '#lib/GhostRows.svelte';
	import { beat, entityCover } from '#lib/stagger.ts';
	import {
		ResolvedAlerts,
		alertHeadline,
		alertMessage,
		resolutionLine
	} from '#lib/review.svelte.ts';
	import { day } from '#lib/format.ts';

	const history = new ResolvedAlerts();

	$effect(() => {
		void history.load();
	});
</script>

<svelte:head>
	<title>Resolved · Fabled Librarian</title>
</svelte:head>

<PageHeader title="Resolved" back={{ href: '/inbox?tab=review', label: 'Inbox' }}>
	Alerts that have left the queue, newest first — dismissed by someone, or withdrawn by the scanner
	once what it reported stopped being true.
</PageHeader>

{#if history.error}
	<p class="fs-form-error" role="alert">{history.error}</p>
{/if}

{#if history.loading}
	<GhostRows count={4} cover label="Loading resolved alerts" />
{:else if history.isEmpty}
	<EmptyState title="Nothing resolved yet">
		When an alert is dismissed, or the scanner withdraws one, it is recorded here with who did it
		and when.
	</EmptyState>
{:else if !history.error}
	<ul class="fs-list">
		{#each history.items as a, index (a.id)}
			<!-- The same card as the queue's, so an alert is recognisable as the
			     one that was answered. -->
			<BookRow
				cover={entityCover(a.entity_kind, a.entity_id) || undefined}
				title={alertHeadline(a.kind)}
				by={a.book_title || a.entity_kind}
				beat={beat(index)}
			>
				{#if alertMessage(a.detail)}
					<p class="fs-finding">{alertMessage(a.detail)}</p>
				{/if}
				<p class="outcome">
					{resolutionLine(a)}{#if day(a.resolved_at)}<span class="muted">
							· {day(a.resolved_at)}</span
						>{/if}
				</p>
			</BookRow>
		{/each}
	</ul>

	<AutoLoad list={history} what="more alerts" />
{/if}

<style>
	.outcome {
		margin: 0;
		font-size: var(--fs-size-body-sm);
	}
</style>

<script lang="ts">
	// One series: every place in it in reading order, each place's book with
	// the copies held of it, and one action that starts the reader where they
	// are. A place between two others (0.5, 15.1) sits between them; a place
	// the series gives no number comes last; an omnibus is listed at each
	// place it holds. A book of the series not in the reader's library is a
	// gap at its place: its cover dimmed and said so in words, nothing to
	// press.
	import { page } from '$app/state';
	import CoverArt from '#lib/CoverArt.svelte';
	import EmptyState from '#lib/EmptyState.svelte';
	import GhostTiles from '#lib/GhostTiles.svelte';
	import PageHeader from '#lib/PageHeader.svelte';
	import Tick from '#lib/Tick.svelte';
	import { authorHref, bookHref, seriesHref } from '#lib/links.ts';
	import {
		SeriesView,
		seriesCopyLabel,
		seriesCount,
		seriesLeadCopy,
		seriesNextVerb,
		seriesPlace
	} from '#lib/seriespage.svelte.ts';
	import { beat } from '#lib/stagger.ts';

	const view = new SeriesView();
	const id = $derived(page.params?.id ?? '');
	$effect(() => {
		if (id) void view.load(id);
	});

	const next = $derived(view.series?.next);
	const nextCopy = $derived(next ? seriesLeadCopy(next) : undefined);
</script>

<svelte:head>
	<title>{view.series ? `${view.series.name} · Series` : 'Series'} · Fabled Librarian</title>
</svelte:head>

<p class="back"><a class="fs-back" href="/library/series">← All series</a></p>

{#if view.missing}
	<EmptyState title="No such series">
		None of this series' books is in a library you can open.
		{#snippet action()}
			<a class="fs-btn" href="/library/series">Back to the series</a>
		{/snippet}
	</EmptyState>
{:else if view.error}
	<p class="fs-form-error" role="alert">{view.error}</p>
{:else if view.loading}
	<GhostTiles count={6} min="18rem" label="Loading the series" />
{:else if view.series}
	{@const s = view.series}
	<PageHeader title={s.name} count={seriesCount(s)}>
		{#snippet actions()}
			{#if next && nextCopy}
				<a class="fs-btn" href={bookHref(nextCopy.id)}>
					{seriesNextVerb(s)}: {next.title}
				</a>
			{/if}
		{/snippet}
	</PageHeader>

	{#if s.author || s.also_in.length > 0}
		<p class="facts">
			{#if s.author}
				<span>By <a href={authorHref(s.author.id)}>{s.author.name}</a></span>
			{/if}
			{#if s.also_in.length > 0}
				<span>
					Also part of
					{#each s.also_in as o, i (o.id)}{i > 0 ? ', ' : ''}<a href={seriesHref(o.id)}>{o.name}</a
						>{/each}
				</span>
			{/if}
		</p>
	{/if}

	<ol class="fs-list">
		{#each s.volumes as v, index (`${v.work_id ?? ''}:${v.position ?? ''}`)}
			{@const lead = seriesLeadCopy(v)}
			<li
				class="place fs-deal"
				class:next={!v.absent && v.work_id === next?.work_id && v.position === next?.position}
				class:absent={v.absent}
				style="--beat: {beat(index)}"
			>
				<span class="at">{seriesPlace(v)}</span>
				{#if v.absent}
					<span class="cover">
						<CoverArt src={v.cover_url} title={v.title} dim />
						<!-- Said on the art, in words: a gap cannot be mistaken for a
						     book on the shelf at a glance. -->
						<span class="gap">Not in your library</span>
					</span>
					<div class="fs-list-what">
						<span class="title">{v.title}</span>
					</div>
				{:else}
					{#if lead}
						<a
							class="cover"
							href={bookHref(lead.id)}
							class:square={lead.format === 'audiobook'}
							tabindex="-1"
							aria-hidden="true"
						>
							<CoverArt src={lead.cover_url} title={v.title} />
							{#if v.finished}<Tick size="sm" />{/if}
						</a>
					{/if}
					<div class="fs-list-what">
						<a class="title" href={lead ? bookHref(lead.id) : undefined}>{v.title}</a>
						{#if v.finished}
							<span class="muted state">Finished</span>
						{:else if lead && lead.state === 'in_progress'}
							<span class="muted state">{Math.round(lead.progress_pct ?? 0)}% through</span>
						{/if}
						<ul class="copies" aria-label="Copies held">
							{#each v.copies as c (c.id)}
								<li><a href={bookHref(c.id)}>{seriesCopyLabel(c)}</a></li>
							{/each}
						</ul>
					</div>
				{/if}
			</li>
		{/each}
	</ol>
{/if}

<style>
	.back {
		margin: 0 0 var(--fs-space-4);
	}
	.facts {
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-2) var(--fs-space-5);
		margin: 0 0 var(--fs-space-5);
		color: var(--fs-text-secondary);
	}
	.place {
		display: grid;
		grid-template-columns: 4.5rem auto 1fr;
		align-items: center;
		gap: var(--fs-space-4);
		padding: var(--fs-space-3);
		border: var(--fs-border);
		border-radius: var(--fs-radius-md);
		background: var(--fs-surface-raised);
	}
	/* The reader's next book: the one place on the page the accent marks. */
	.place.next {
		border-color: var(--fs-accent);
	}
	.at {
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
		font-variant-numeric: tabular-nums;
	}
	.cover {
		position: relative;
		display: block;
		height: 5rem;
		aspect-ratio: 2 / 3;
		overflow: hidden;
		border-radius: var(--fs-radius-sm);
		background: var(--fs-surface-page);
	}
	.cover.square {
		aspect-ratio: 1;
	}
	/* A gap: the frame dashed and the words on the art, as a book card not on
	   the shelf is. */
	.place.absent {
		border-style: dashed;
		background: transparent;
	}
	.gap {
		position: absolute;
		left: 0;
		right: 0;
		bottom: 0;
		padding: 0 var(--fs-space-1);
		background: var(--fs-surface-page);
		border-top: var(--fs-border);
		font-size: var(--fs-size-tiny);
		font-weight: var(--fs-weight-medium);
		letter-spacing: var(--fs-tracking-tiny);
		text-transform: uppercase;
		text-align: center;
		color: var(--fs-text-secondary);
	}
	.absent .title {
		color: var(--fs-text-secondary);
	}
	.title {
		font-weight: var(--fs-weight-medium);
		color: inherit;
	}
	.state {
		font-size: var(--fs-size-body-sm);
	}
	.copies {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-1) var(--fs-space-3);
		font-size: var(--fs-size-body-sm);
	}
	@media (max-width: 30rem) {
		.place {
			grid-template-columns: auto 1fr;
		}
		.at {
			grid-column: 1 / -1;
		}
	}
</style>

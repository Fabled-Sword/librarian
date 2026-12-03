<script lang="ts">
	// Narrators: a grid of the people whose voice is on the audiobooks on your
	// shelf, each opening a page of the books they read.
	import AuthorCard from '#lib/AuthorCard.svelte';
	import AutoLoad from '#lib/AutoLoad.svelte';
	import EmptyState from '#lib/EmptyState.svelte';
	import GhostTiles from '#lib/GhostTiles.svelte';
	import PageHeader from '#lib/PageHeader.svelte';
	import { count } from '#lib/format.ts';
	import { narratorHref } from '#lib/links.ts';
	import { NarratorList } from '#lib/narrators.svelte.ts';
	import { beat } from '#lib/stagger.ts';

	const list = new NarratorList();
	void list.load();
</script>

<svelte:head>
	<title>Narrators · Library · Fabled Librarian</title>
</svelte:head>

<PageHeader
	title="Narrators"
	inNavbar
	count={list.total !== null && !list.loading ? count(list.total, 'narrator') : undefined}
>
	Everyone whose voice is on an audiobook on your shelf.
</PageHeader>

{#if list.error}
	<p class="fs-form-error" role="alert">{list.error}</p>
{:else if list.loading}
	<GhostTiles count={12} ratio="1" label="Loading the narrators" />
{:else if list.isEmpty}
	<EmptyState title="No narrators yet">
		A narrator shows here once an audiobook on your shelf names who reads it.
	</EmptyState>
{:else}
	<ul class="fs-tiles">
		{#each list.items as n, index (n.id)}
			<li class="fs-deal" style="--beat: {beat(index)}">
				<AuthorCard author={n} href={narratorHref(n.id)} />
			</li>
		{/each}
	</ul>

	<AutoLoad {list} what="more narrators" />
{/if}

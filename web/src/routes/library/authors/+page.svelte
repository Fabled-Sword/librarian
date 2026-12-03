<script lang="ts">
	import EmptyState from '#lib/EmptyState.svelte';
	import PageHeader from '#lib/PageHeader.svelte';
	// Authors: a grid of the people who wrote the books on your shelf, each
	// opening a page of their own with their books.
	import { onMount } from 'svelte';
	import AutoLoad from '#lib/AutoLoad.svelte';
	import GhostTiles from '#lib/GhostTiles.svelte';
	import { beat } from '#lib/stagger.ts';
	import AuthorCard from '#lib/AuthorCard.svelte';
	import { session } from '#lib/session.svelte.ts';
	import { CatalogueAuthors } from '#lib/authors.svelte.ts';
	import { count } from '#lib/format.ts';

	const cat = new CatalogueAuthors();

	onMount(() => {
		void cat.load();
	});
</script>

<svelte:head>
	<title>Authors · Fabled Librarian</title>
</svelte:head>

<PageHeader
	title="Authors"
	inNavbar
	count={cat.total !== null && !cat.loading ? count(cat.total, 'author') : undefined}
>
	Everyone who wrote a book on your shelf.
</PageHeader>

{#if cat.error}
	<p class="fs-form-error" role="alert">{cat.error}</p>
{:else if cat.loading}
	<GhostTiles count={12} ratio="1" label="Loading the authors" />
{:else if cat.isEmpty}
	{#if session.user?.is_admin}
		<EmptyState title="No authors yet">
			Authors arrive with their books. Scan a library and they appear here.
			{#snippet action()}
				<a class="fs-btn" href="/settings?tab=libraries">Scan a library</a>
			{/snippet}
		</EmptyState>
	{:else}
		<EmptyState title="No authors yet">There are no books on your shelf yet.</EmptyState>
	{/if}
{:else}
	<ul class="fs-tiles">
		{#each cat.authors as a, index (a.id)}
			<li class="fs-deal" style="--beat: {beat(index)}">
				<AuthorCard author={a} />
			</li>
		{/each}
	</ul>

	<AutoLoad list={cat} what="more authors" />
{/if}

<script lang="ts">
	import PageHeader from '#lib/PageHeader.svelte';
	import ReviewQueues from '#lib/inbox/ReviewQueues.svelte';

	// Everything waiting on a person, in one place with one badge: the review
	// queues, scoped to the libraries you manage. What only explains why a book
	// looks the way it does stays with the book.
</script>

<svelte:head>
	<title>Inbox · Fabled Librarian</title>
</svelte:head>

<PageHeader title="Inbox" inNavbar>What is waiting on you to decide.</PageHeader>

<div class="panel">
	<ReviewQueues />
</div>

<style>
	.panel {
		margin-top: var(--fs-space-5);
	}
</style>

<script lang="ts">
	// The page's empty state when the reader has no library at all: an admin
	// is sent to make one, anyone else is told nothing is shared with them yet.
	// Home, Library → Books and Library → Series each show this before any
	// "nothing scanned" or "nothing in that state", because neither of those
	// means anything without a library to look in.
	import EmptyState from './EmptyState.svelte';
	import { session } from './session.svelte';
</script>

{#if session.user?.is_admin}
	<EmptyState title="No libraries yet">
		Add a library and point it at the folder your books are already in. Nothing is moved or copied —
		it is catalogued where it sits.
		{#snippet action()}
			<a class="fs-btn" href="/setup">Set up the server</a>
		{/snippet}
	</EmptyState>
{:else}
	<EmptyState title="Nothing shared with you yet">
		An administrator can grant you access to a library.
	</EmptyState>
{/if}

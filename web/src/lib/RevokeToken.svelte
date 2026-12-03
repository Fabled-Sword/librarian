<script lang="ts">
	// One token's Revoke button, which asks once before it revokes. The
	// question says what revoking it stops; the asking and the revoke itself
	// are the ApiTokens' the list belongs to.
	import type { Snippet } from 'svelte';
	import ConfirmInline from './ConfirmInline.svelte';
	import type { ApiToken, ApiTokens } from './apitokens.svelte';

	let { keep, token, children }: { keep: ApiTokens; token: ApiToken; children: Snippet } = $props();
</script>

{#if keep.asking === token.id}
	<ConfirmInline
		confirm="Revoke it"
		busyLabel="Revoking…"
		busy={keep.revoking}
		onconfirm={() => keep.revoke(token)}
		oncancel={() => (keep.asking = null)}
	>
		{@render children()}
	</ConfirmInline>
{:else}
	<button class="fs-btn fs-btn--ghost" onclick={() => (keep.asking = token.id)}>Revoke</button>
{/if}

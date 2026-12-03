<script lang="ts">
	// The line under a form field: what is wrong with it when
	// the server said, and otherwise its help, if it has any. Settings and the
	// register page wrote this `{#if}` around fs-field-error two dozen times,
	// each reading the error twice.
	import type { Snippet } from 'svelte';

	let {
		error = '',
		children
	}: {
		/** The server's word on this field, or '' when there is none. */
		error?: string;
		/** The help shown while nothing is wrong. */
		children?: Snippet;
	} = $props();
</script>

{#if error}
	<span class="fs-field-error">{error}</span>
{:else if children}
	<span class="muted">{@render children()}</span>
{/if}

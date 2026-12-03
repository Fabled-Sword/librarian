<script lang="ts">
	// The top of a person's page, an author's or a narrator's: their face, or
	// their initials when there is no portrait, their name as the page's h1,
	// and one line on what of theirs is on your shelf.
	import { initials } from './format';

	let { name, portrait, tally }: { name: string; portrait?: string; tally: string } = $props();
</script>

<header class="who">
	{#if portrait}
		<img class="face" src={portrait} alt="" aria-hidden="true" />
	{:else}
		<span class="face initials" aria-hidden="true">{initials(name)}</span>
	{/if}
	<div class="who-text">
		<h1>{name}</h1>
		<p class="muted tally">{tally}</p>
	</div>
</header>

<style>
	.who {
		display: flex;
		align-items: center;
		gap: var(--fs-space-4);
		flex-wrap: wrap;
		margin-bottom: var(--fs-space-6);
	}
	/* Reserved at a fixed size whether or not a picture arrives, so the header
	   does not jump as the portrait loads. */
	.face {
		flex: none;
		width: 4.5rem;
		height: 4.5rem;
		border-radius: var(--fs-radius-pill);
		object-fit: cover;
		background: var(--fs-surface-hover);
	}
	.initials {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		font-family: var(--fs-font-display);
		font-size: var(--fs-size-h3);
		color: var(--fs-text-tertiary);
		letter-spacing: var(--fs-tracking-tiny);
	}
	.who-text {
		flex: 1;
		min-width: 12rem;
	}
	.tally {
		margin: var(--fs-space-1) 0 0;
		font-size: var(--fs-size-body-sm);
	}
</style>

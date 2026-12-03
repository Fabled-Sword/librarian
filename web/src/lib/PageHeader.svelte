<!--
	The top of a page: its title, what the page is for, and the page-wide
	controls, the same on every page.

	Before this, eleven routes each wrote their own <h1> and lede. They came out
	at three sizes, two weights and five spacings, /account's heading had no
	style at all, and the lede wrapped at a different width on every page.
	A book's or an author's page is not a header of this kind (the cover sits
	beside the title), but those pages use the same global heading, so they
	still agree with it.

	`count` is the quiet figure beside the title ("12 waiting", "340 authors").
	`actions` holds the page-wide controls, on the right on a wide screen and
	below the title on a phone. The children are the lede: one or two
	sentences on what the page is for.

	`inNavbar` is for a page the navbar already names, with its entry
	underlined: the title said nothing that the bar
	did not, and it cost the page its first lines. The <h1> stays for a screen
	reader and the tab's outline. When it was the only thing in the header, the
	header's margin goes too, so the page starts at its first control.
-->
<script lang="ts">
	import type { Snippet } from 'svelte';

	let {
		title,
		inNavbar = false,
		count,
		back,
		actions,
		children
	}: {
		title: string;
		/** The navbar names this page, so the title is for a screen reader only. */
		inNavbar?: boolean;
		count?: string;
		/** A parent page, for a page one level down (Resolved under Review). */
		back?: { href: string; label: string };
		actions?: Snippet;
		children?: Snippet;
	} = $props();
</script>

{#if inNavbar && !back && !count && !actions && !children}
	<h1 class="fs-sr">{title}</h1>
{:else}
	<header class="page-header">
		{#if back}
			<a class="fs-back" href={back.href}>← {back.label}</a>
		{/if}
		{#if inNavbar && !count && !actions}
			<h1 class="fs-sr">{title}</h1>
		{:else}
			<div class="title-row">
				<div class="title">
					<h1 class:fs-sr={inNavbar}>{title}</h1>
					{#if count}
						<span class="muted">{count}</span>
					{/if}
				</div>
				{#if actions}
					<div class="fs-actions">{@render actions()}</div>
				{/if}
			</div>
		{/if}
		{#if children}
			<p class="fs-lede">{@render children()}</p>
		{/if}
	</header>
{/if}

<style>
	.page-header {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
		margin: 0 0 var(--fs-space-6);
	}
	.title-row {
		display: flex;
		justify-content: space-between;
		align-items: baseline;
		gap: var(--fs-space-3) var(--fs-space-4);
		flex-wrap: wrap;
	}
	.title {
		display: flex;
		align-items: baseline;
		gap: var(--fs-space-3);
		flex-wrap: wrap;
	}
</style>

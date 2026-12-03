<script lang="ts">
	import StatusChip from './StatusChip.svelte';
	import { page } from '$app/state';
	import { session } from './session.svelte';
	import Logo from '#lib/Logo.svelte';
	import NavSearch from '#lib/NavSearch.svelte';
	import UserMenu from '#lib/UserMenu.svelte';
	import { badge } from '#lib/review.svelte.ts';
	import { publishHeight } from '#lib/measure.ts';

	let { children } = $props();

	// Nav lives here rather than in the layout so there is one list to add to.
	// `admin` entries are hidden from non-admins — decoratively, not as
	// security: every admin endpoint is gated server-side by RequireAdmin, and
	// hiding a link has never stopped anyone typing a URL.
	//
	// Four entries: what to read next, everything on the shelf, what waits on
	// you, and how it is set up. Account settings are the username's menu.
	const nav = [
		{ href: '/', label: 'Home', admin: false },
		// Every book, author and series on the shelf, browsed by hand.
		{ href: '/library', label: 'Library', admin: false },
		// Everything waiting on a person. Shown to an admin always, and to
		// anyone else only when something is actually waiting.
		{ href: '/inbox', label: 'Inbox', admin: false, when: () => inboxHas },
		{ href: '/settings', label: 'Settings', admin: true }
	];

	// The review count, fetched once. A decision waiting on the operator is
	// worth seeing without going to look for it — that is the whole reason the
	// queue is a nav entry rather than a settings tab.
	//
	// The count lives in a module singleton so the badge and the page can never
	// disagree: answering an item on /review decrements the same number this
	// reads, with no second request and no polling.
	$effect(() => {
		if (session.user) void badge.refresh();
	});

	// A PREFIX match rather than equality, so a nav entry stays lit on its own
	// sub-pages: Library must not go dark the moment you open an author,
	// which is a page it owns. '/' is special-cased
	// because every path starts with it.
	function isActive(href: string): boolean {
		const here = page.url.pathname;
		if (href === '/') return here === '/';
		return here === href || here.startsWith(href + '/');
	}

	function visible(item: { href: string; admin: boolean; when?: () => boolean }): boolean {
		if (item.admin && session.user?.is_admin !== true) return false;
		return item.when ? item.when() : true;
	}

	// One number for the Inbox: the review queues, read from the same singleton
	// the Inbox counts with, so the badge and the page can never disagree.
	const waiting = $derived(badge.count);

	// Whether the Inbox is worth an entry: always for an admin, otherwise only
	// when something is waiting.
	const inboxHas = $derived(session.user?.is_admin === true || waiting > 0);

	// The bar is STICKY, so it covers whatever scrolls under it — and a page
	// that wants to put something just below it (the review queue's error
	// banner) has to know how tall it is. Published rather than assumed, for
	// the same reason Player.svelte measures itself: the header grows when the
	// wordmark wraps, and a constant would be wrong on exactly the narrow
	// screens where a covered message is hardest to find.
	let bar = $state<HTMLElement | null>(null);
	$effect(() => (bar ? publishHeight(bar, '--fl-header-height') : undefined));
</script>

<div class="shell">
	<header bind:this={bar}>
		<a class="wordmark" href="/">
			<Logo size="3rem" />
			<span>Fabled Librarian</span>
		</a>

		<nav>
			{#each nav as item (item.href)}
				{#if visible(item)}
					<a
						href={item.href}
						class:active={isActive(item.href)}
						aria-current={isActive(item.href) ? 'page' : undefined}
					>
						{item.label}
						{#if item.href === '/inbox' && waiting > 0}
							<span class="waiting"><StatusChip tone="accent" count>{waiting}</StatusChip></span>
						{/if}
					</a>
				{/if}
			{/each}
		</nav>

		<NavSearch />

		<div class="account"><UserMenu /></div>
	</header>

	<main>
		{@render children()}
	</main>
</div>

<style>
	.shell {
		min-height: 100vh;
		display: flex;
		flex-direction: column;
	}

	header {
		display: flex;
		align-items: center;
		gap: var(--fs-space-6);
		/* The nav goes with you. The review queue and the library are both
		   long scrolling lists, and reaching another section meant scrolling
		   all the way back to the top to find the link. Below the player's
		   z-index (20): the transport is the one thing that outranks the nav. */
		position: sticky;
		top: 0;
		z-index: 10;
		/* min-height, not height, so the bar grows to fit the mark rather than
		   the mark being capped by the bar. --fs-layout-header is a house token
		   and stays the FLOOR; overriding it here would diverge the app from
		   the design system to solve a layout problem that is ours. */
		min-height: var(--fs-layout-header);
		padding: var(--fs-space-2) var(--fs-layout-page-pad);
		border-bottom: var(--fs-border);
		background: var(--fs-surface-raised);
	}

	/* The wordmark is one of the four places the house style permits the
	   accent. Never on an action button, never as body text. */
	.wordmark {
		display: flex;
		align-items: center;
		gap: var(--fs-space-2);
		font-family: var(--fs-font-display);
		font-size: var(--fs-size-h3);
		font-weight: var(--fs-weight-medium);
		/* The mark inherits this through currentColor, so the two can never
		   drift apart — there is no second place to change the logo's colour. */
		color: var(--fs-accent);
		text-decoration: none;
		white-space: nowrap;
	}

	/* Below the narrowest breakpoint the mark carries the identity on its own.
	   A wordmark that wraps or truncates reads as a bug, and the mark is the
	   half that survives being small. */
	@media (max-width: 30rem) {
		.wordmark span {
			display: none;
		}
	}

	.waiting {
		margin-left: var(--fs-space-1);
	}

	nav {
		display: flex;
		gap: var(--fs-space-4);
		flex: 1;
	}
	nav a {
		/* An entry and its badge are one thing: a count under its word read as
		   a stray number on a phone. */
		display: inline-flex;
		align-items: center;
		white-space: nowrap;
		color: var(--fs-text-secondary);
		text-decoration: none;
		font-size: var(--fs-size-body-sm);
		padding: var(--fs-space-1) 0;
		border-bottom: var(--fs-border-mark-width) solid transparent;
	}
	nav a:hover {
		color: var(--fs-text-primary);
	}
	/* The active marker is a border, not a background fill: the accent marks,
	   it does not highlight. */
	nav a.active {
		color: var(--fs-text-primary);
		border-bottom-color: var(--fs-accent);
	}

	main {
		flex: 1;
		width: 100%;
		max-width: var(--fs-layout-page-max);
		margin: 0 auto;
		padding: var(--fs-space-7) var(--fs-layout-page-pad);
		/* Room for the player, which is fixed to the bottom and would otherwise
		   cover the last row. The variable is published by Player.svelte and
		   absent when nothing is playing, so this costs nothing the rest of the
		   time. */
		padding-bottom: calc(var(--fs-space-7) + var(--fl-player-height, 0px));
		box-sizing: border-box;
	}

	/* ON A PHONE, TWO ROWS: on one row the entries squeeze between the mark and
	   the menu, Inbox's count falls under its word, and the menu wraps onto a
	   row of its own as a bare caret.
	   The mark, the search and your menu share the first row; the nav has the
	   second to itself, and scrolls sideways rather than wrapping if a narrow
	   screen still cannot hold it. */
	@media (max-width: 600px) {
		header {
			gap: var(--fs-space-2) var(--fs-space-3);
			flex-wrap: wrap;
		}
		.wordmark {
			order: 1;
		}
		/* NavSearch is order 2 at this width. */
		.account {
			order: 3;
		}
		nav {
			order: 4;
			flex: 1 1 100%;
			gap: var(--fs-space-4);
			overflow-x: auto;
			scrollbar-width: none;
		}
	}
</style>

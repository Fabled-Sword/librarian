<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { untrack } from 'svelte';

	import '../app.css';
	import AuthForm from '#lib/AuthForm.svelte';
	import Player from '#lib/Player.svelte';
	import Shell from '#lib/Shell.svelte';
	import { messageFor } from '#lib/api.ts';
	import { session } from '#lib/session.svelte.ts';

	let { children } = $props();

	/** Routes reachable without being signed in. */
	const PUBLIC = ['/login', '/register'];

	let bootError = $state('');

	// The reader hosted by another app (?embed): the host is its
	// server and its session, so the page asks no one who is signed in, and
	// is drawn alone — no shell, no player.
	const hosted = $derived(
		/^\/books\/[^/]+\/read$/.test(page.url.pathname) && page.url.searchParams.has('embed')
	);

	// Resolve who is signed in exactly once, at startup. Not in `+layout.ts`:
	// a load function would re-run on every client navigation and re-ask the
	// server who we are on each link click.
	$effect(() => {
		untrack(async () => {
			if (hosted) return;
			try {
				await session.refresh();
			} catch (err) {
				// A network or server failure, NOT a 401 — session.refresh
				// swallows those. Showing "sign in" here would be a lie: the
				// person may well be signed in and the server simply cannot
				// say so.
				bootError = messageFor(err, 'Could not start the app.');
			}
		});
	});

	// The guard. Reads state and navigates; it writes none, which is what keeps
	// it from re-triggering itself.
	$effect(() => {
		if (hosted || !session.loaded || bootError) return;

		const path = page.url.pathname;
		const isPublic = PUBLIC.includes(path);

		if (!session.user && !isPublic) {
			// returnTo, so signing in lands where the person was actually going
			// rather than dumping them on the home page. Encoded because a
			// deep link carries its own query string.
			goto(`/login?returnTo=${encodeURIComponent(page.url.pathname + page.url.search)}`, {
				replace: true
			});
			return;
		}

		if (session.user && isPublic) {
			goto('/', { replace: true });
		}
	});

	// Three states, and conflating any two of them is a bug:
	//   not loaded  → say nothing yet (a flash of the login screen otherwise)
	//   bootError   → the server is unreachable; a login form would be useless
	//   loaded      → the guard above has decided, so render
	const showShell = $derived(session.loaded && !!session.user && !bootError);

	// The ebook reader takes the whole window: a book is read without
	// the app's navigation around it, and the reader has its own way back.
	const bare = $derived(/^\/books\/[^/]+\/read$/.test(page.url.pathname));
</script>

{#if hosted}
	{@render children()}
{:else if bootError}
	<!-- The sign-in page's frame (AuthForm): the same card in the same place,
	     so a server that cannot be reached looks like the app, not a stray box.
	     Its one action is the form's submit, which reloads. -->
	<AuthForm
		onsubmit={(e) => {
			e.preventDefault();
			location.reload();
		}}
	>
		<p class="fs-form-error">{bootError}</p>
		<button class="fs-btn fs-btn--ghost" type="submit">Try again</button>
	</AuthForm>
{:else if !session.loaded}
	<!-- Deliberately blank. A spinner here would flash on every load for the
	     few milliseconds /me takes, which reads as jank rather than progress. -->
	<div class="boot" aria-busy="true"></div>
{:else if showShell}
	{#if bare}
		{@render children()}
	{:else}
		<Shell>
			{@render children()}
		</Shell>
	{/if}
	<!-- Outside Shell, and mounted for the whole signed-in session: a player
	     that is torn down and rebuilt by navigation is not a player. This is
	     the one component that must outlive every route. -->
	<Player />
{:else}
	<!-- Login and register draw their own page: no nav, nothing to sign out of. -->
	{@render children()}
{/if}

<style>
	.boot {
		min-height: 100vh;
		display: grid;
		place-items: center;
		padding: var(--fs-layout-page-pad);
	}
</style>

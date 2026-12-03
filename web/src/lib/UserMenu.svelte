<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { api } from './api';
	import Icon from './Icon.svelte';
	import Menu, { type MenuItem } from './Menu.svelte';
	import { session } from './session.svelte';

	// THE USERNAME IS THE ACCOUNT'S MENU. What belongs to you rather than to
	// the library — your settings, signing out — sits behind your own name.
	//
	// Room is left for a profile editor and "reviews you've left" when those
	// exist; they are not faked here with entries that go nowhere.

	let signingOut = $state(false);

	// THE APP FIRST, when the server offers one. It leads to the card on
	// Account rather than straight to the file, because the card says how to
	// install it and which address to sign in with. A server built without the
	// app answers no_client_apk, and then the entry is not there — a menu
	// entry that goes nowhere is worse than none.
	let offersApp = $state(false);
	onMount(async () => {
		try {
			const client = await api.get<{ apk_url?: string }>('/api/client/version');
			offersApp = Boolean(client.apk_url);
		} catch {
			// No app to offer, or no answer: the entry stays away either way.
		}
	});

	const items = $derived<MenuItem[]>([
		...(offersApp ? [{ label: 'Get the Android app', href: '/account#android-app' }] : []),
		{ label: 'Account', href: '/account' },
		{ label: signingOut ? 'Signing out…' : 'Sign out', onselect: signOut, disabled: signingOut }
	]);

	async function signOut() {
		signingOut = true;
		try {
			await session.logout();
			await goto('/login');
		} finally {
			// Cleared in a finally, so a failed navigation leaves a usable
			// entry rather than one stuck disabled.
			signingOut = false;
		}
	}
</script>

<Menu label="Your account" look="quiet" align="right" {items}>
	{#snippet trigger()}
		<span class="person"
			><Icon name="person" /><span class="fs-sr">{session.user?.display_name}</span></span
		>
		<span class="name">{session.user?.display_name}</span>
		<span class="caret" aria-hidden="true">▾</span>
	{/snippet}
</Menu>

<style>
	.caret {
		font-size: 0.8em;
	}
	/* On a phone the name gives way to a person, so the menu still has
	   something to tap — a caret alone was a speck. The name stays inside it
	   for a screen reader, so the button is still called what it is. */
	.person {
		display: none;
	}
	@media (max-width: 600px) {
		.name {
			display: none;
		}
		.person {
			display: inline-flex;
		}
	}
</style>

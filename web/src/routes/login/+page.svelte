<script lang="ts">
	import AuthForm from '#lib/AuthForm.svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';

	import { fieldsOf, messageFor } from '#lib/api.ts';
	import { session } from '#lib/session.svelte.ts';

	let username = $state('');
	let password = $state('');
	let remember = $state(false);
	let busy = $state(false);
	let error = $state('');

	// On a fresh instance there is nobody to sign in as, so offering a sign-in
	// form is a dead end. The setup window turns this screen into the one that
	// creates the administrator instead.
	const setupMode = $derived(session.setupOpen && !session.user);

	const closesAt = $derived(
		session.setupClosesAt ? new Date(session.setupClosesAt).toLocaleTimeString() : ''
	);

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (busy) return;
		busy = true;
		error = '';
		try {
			if (setupMode) {
				await session.register({
					username,
					display_name: username,
					password,
					invite: ''
				});
			} else {
				await session.login(username, password, remember);
			}
			const returnTo = page.url.searchParams.get('returnTo') ?? '/';
			// Only same-site paths. Without this check, returnTo is an open
			// redirect: a crafted link signs someone in and then sends them to
			// somebody else's page.
			const target = returnTo.startsWith('/') && !returnTo.startsWith('//') ? returnTo : '/';
			// A returnTo naming no page here (an old bookmark) makes goto
			// reject, and the catch below would then report a sign-in that
			// worked as one that failed. Home instead.
			try {
				await goto(target);
			} catch {
				await goto('/');
			}
		} catch (err) {
			const problems = fieldsOf(err);
			if (problems) {
				error = Object.values(problems).join(' ');
			} else {
				// messageFor is what distinguishes "wrong password" from "the
				// server is unreachable". Rendering err.message directly would
				// collapse them, and telling someone their password is wrong
				// when the server is down sends them to reset a password that
				// was fine.
				error = messageFor(err, 'Could not sign in.');
			}
			// What they typed is deliberately NOT cleared, on any failure.
			// Wiping the password field after a network blip makes someone
			// retype a password that was correct.
		} finally {
			busy = false;
		}
	}
</script>

<svelte:head>
	<title>{setupMode ? 'Set up Fabled Librarian' : 'Sign in · Fabled Librarian'}</title>
</svelte:head>

<AuthForm onsubmit={submit}>
	{#if setupMode}
		<p class="lede">
			No accounts exist yet. The first one created becomes the administrator, and no invite is
			needed.
		</p>
		{#if closesAt}
			<p class="hint">
				This is open until {closesAt}. If it closes before you finish, restart the service for a
				fresh window.
			</p>
		{/if}
	{/if}

	{#if error}
		<p class="fs-form-error" role="alert">{error}</p>
	{/if}

	<div class="fs-field">
		<label for="username">Username</label>
		<!-- svelte-ignore a11y_autofocus -->
		<input
			id="username"
			class="fs-input"
			bind:value={username}
			autocomplete="username"
			autocapitalize="none"
			autocorrect="off"
			required
			autofocus
		/>
	</div>

	<div class="fs-field">
		<label for="password">Password</label>
		<input
			id="password"
			class="fs-input"
			type="password"
			bind:value={password}
			autocomplete={setupMode ? 'new-password' : 'current-password'}
			required
		/>
		{#if setupMode}
			<span class="hint">At least 10 characters. A short phrase works well.</span>
		{/if}
	</div>

	{#if !setupMode}
		<label class="fs-check fs-check--quiet">
			<input type="checkbox" bind:checked={remember} />
			Stay signed in on this device
		</label>
	{/if}

	<button class="fs-btn fs-btn--prominent" type="submit" disabled={busy}>
		{#if busy}
			{setupMode ? 'Creating…' : 'Signing in…'}
		{:else}
			{setupMode ? 'Create administrator' : 'Sign in'}
		{/if}
	</button>

	{#if !setupMode}
		<p class="hint">
			New accounts are by invite. Ask an administrator for a link if you do not have one.
		</p>
	{/if}
</AuthForm>

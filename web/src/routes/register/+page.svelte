<script lang="ts">
	import FieldNote from '#lib/FieldNote.svelte';
	import AuthForm from '#lib/AuthForm.svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';

	import { fieldsOf, messageFor } from '#lib/api.ts';
	import { session } from '#lib/session.svelte.ts';

	// The invite arrives in the URL — this is the page an invite link opens.
	// Prefilled rather than asked for: the person following the link should not
	// have to find and paste a token out of their own address bar.
	const invite = $derived(page.url.searchParams.get('invite') ?? '');

	let username = $state('');
	let displayName = $state('');
	let password = $state('');
	let busy = $state(false);
	let error = $state('');
	// Per-field problems from a 422, shown under the field they belong to. The
	// server reports all of them at once, so the form shows all of them at once.
	let fields = $state<Record<string, string>>({});

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (busy) return;
		busy = true;
		error = '';
		fields = {};
		try {
			await session.register({
				username,
				display_name: displayName || username,
				password,
				invite
			});
			// The first account, made without an invite, is the admin of a server
			// nobody has set up yet: straight into setup.
			await goto(!invite && session.user?.is_admin ? '/setup' : '/');
		} catch (err) {
			const problems = fieldsOf(err);
			if (problems) {
				fields = problems;
			} else {
				error = messageFor(err, 'Could not create the account.');
			}
		} finally {
			busy = false;
		}
	}
</script>

<svelte:head>
	<title>Create an account · Fabled Librarian</title>
</svelte:head>

<AuthForm onsubmit={submit}>
	{#if invite}
		<p class="lede">You have been invited. Choose a username and a password to finish.</p>
	{:else}
		<!-- Reached without a token. Say so plainly rather than letting the
		     form be submitted and refused: the person cannot fix this by
		     typing anything, so the fix is to get a link. -->
		<p class="fs-form-error" role="alert">
			This link has no invite on it. Registration is by invite only — ask an administrator for a
			fresh link.
		</p>
	{/if}

	{#if error}
		<p class="fs-form-error" role="alert">{error}</p>
	{/if}

	<div class="fs-field">
		<label for="username">Username</label>
		<input
			id="username"
			class="fs-input"
			bind:value={username}
			autocomplete="username"
			autocapitalize="none"
			autocorrect="off"
			disabled={!invite}
			required
		/>
		<FieldNote error={fields.username} />
	</div>

	<div class="fs-field">
		<label for="display_name">Display name</label>
		<input
			id="display_name"
			class="fs-input"
			bind:value={displayName}
			placeholder={username || 'How other people will see you'}
			autocomplete="name"
			disabled={!invite}
		/>
		<FieldNote error={fields.display_name} />
	</div>

	<div class="fs-field">
		<label for="password">Password</label>
		<input
			id="password"
			class="fs-input"
			type="password"
			bind:value={password}
			autocomplete="new-password"
			disabled={!invite}
			required
		/>
		{#if fields.password}
			<span class="fs-field-error">{fields.password}</span>
		{:else}
			<span class="hint">At least 10 characters. A short phrase works well.</span>
		{/if}
	</div>

	<button class="fs-btn fs-btn--prominent" type="submit" disabled={busy || !invite}>
		{busy ? 'Creating…' : 'Create account'}
	</button>

	<p class="hint"><a href="/login">Already have an account? Sign in.</a></p>
</AuthForm>

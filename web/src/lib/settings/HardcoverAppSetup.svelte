<script lang="ts">
	import { api, fieldsOf, messageFor } from '#lib/api.ts';

	// Setting up Librarian's app on Hardcover, and testing it: the
	// steps with a link that opens, and a Test that asks Hardcover whether
	// the saved client ID will work — before a reader finds out it won't.
	type Check = { ok: boolean; problem?: string; refused_scopes?: string[]; scopes: string[] };

	// What Librarian asks readers for. Listed here so the steps can say what
	// to tick; the Test answers from the server's own list.
	const SCOPES = ['read:me:content', 'read:catalog', 'read:library', 'write:library'];

	let testing = $state(false);
	let result = $state<Check | null>(null);
	let error = $state('');

	async function test() {
		testing = true;
		result = null;
		error = '';
		try {
			result = await api.post<Check>('/api/providers/hardcover/app-check');
		} catch (err) {
			error = fieldsOf(err)?.['hardcover.client_id'] || messageFor(err, 'Could not test the app.');
		} finally {
			testing = false;
		}
	}
</script>

<div class="setup">
	<ol>
		<li>
			<a
				href="https://hardcover.app/account/developer-apps/new"
				target="_blank"
				rel="noopener noreferrer">Create an app on Hardcover</a
			>
			with Application type <strong>Mobile, desktop, or CLI</strong>. Leave Redirect URIs empty.
		</li>
		<li>Under Grant types, keep <strong>Device Authorization Grant</strong> ticked.</li>
		<li>
			Under Scopes, tick at least
			{#each SCOPES as s, i (s)}<code>{s}</code>{i < SCOPES.length - 1 ? ', ' : ''}{/each}. More is
			fine — readers are only ever asked for what Fabled Librarian uses.
		</li>
		<li>Paste the app's client ID above, save it, then test it here.</li>
	</ol>
	<div class="fs-actions">
		<button class="fs-btn fs-btn--ghost" disabled={testing} onclick={test}>
			{testing ? 'Testing…' : 'Test the app'}
		</button>
	</div>
	{#if error}
		<p class="fs-form-error" role="alert">{error}</p>
	{:else if result?.ok}
		<p role="status">Hardcover accepts the app. Readers can connect from their Account page.</p>
	{:else if result}
		<p class="fs-form-error" role="alert">{result.problem}</p>
	{/if}
</div>

<style>
	.setup {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
		padding: var(--fs-space-3);
	}
	ol {
		margin: 0;
		padding-left: var(--fs-space-4);
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
	}
	p {
		margin: 0;
	}
</style>

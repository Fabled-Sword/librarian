<script lang="ts">
	import { api, fieldsOf, messageFor } from '#lib/api.ts';
	import { LANGUAGES, languageLabel, toggleLanguage } from '#lib/languages.ts';
	import { session } from '#lib/session.svelte.ts';

	// The languages this person reads. Their shelves, search and series lists
	// show books in these languages, and books whose language nobody knows.
	let chosen = $state<string[]>([...(session.user?.languages ?? ['en'])]);
	let saving = $state(false);
	let saved = $state(false);
	let error = $state('');

	const unchanged = $derived(chosen.join(',') === (session.user?.languages ?? ['en']).join(','));

	async function save() {
		// Refused here rather than sent: the server folds an empty set to
		// English, which would silently disagree with the empty boxes on screen.
		if (chosen.length === 0) {
			error = 'Pick at least one language.';
			return;
		}
		saving = true;
		saved = false;
		error = '';
		try {
			const res = await api.put<{ languages: string[] }>('/api/account/languages', {
				languages: chosen
			});
			if (session.user) session.user.languages = res.languages;
			chosen = [...res.languages];
			saved = true;
		} catch (err) {
			error = fieldsOf(err)?.languages || messageFor(err, 'Could not save your languages.');
		} finally {
			saving = false;
		}
	}
</script>

<section class="fs-stack fs-card">
	<fieldset class="langs">
		<legend class="fs-name">Languages you read</legend>
		<p class="muted">
			Your library, search and series show books in these languages, plus any book whose language
			isn't known. The first one you tick is your main language.
		</p>
		<div class="langgrid">
			{#each LANGUAGES as l (l.code)}
				<label class="fs-check">
					<input
						type="checkbox"
						checked={chosen.includes(l.code)}
						onchange={() => {
							chosen = toggleLanguage(chosen, l.code);
							saved = false;
						}}
					/>
					{l.label}
				</label>
			{/each}
		</div>
	</fieldset>
	{#if chosen.length > 0}
		<p class="muted">In order: {chosen.map(languageLabel).join(', ')}</p>
	{/if}
	{#if error}
		<p class="fs-form-error" role="alert">{error}</p>
	{:else if saved}
		<p class="muted" role="status">Saved.</p>
	{/if}
	<div class="fs-actions">
		<button class="fs-btn" disabled={saving || unchanged} onclick={save}>
			{saving ? 'Saving…' : 'Save'}
		</button>
	</div>
</section>

<style>
	.langs {
		border: none;
		margin: 0;
		padding: 0;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
	}
	.langs legend {
		padding: 0;
	}
	.langs p {
		margin: 0;
	}
	.langgrid {
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-1) var(--fs-space-3);
		min-width: 0;
	}
</style>

<script lang="ts">
	import Notice from '#lib/Notice.svelte';
	import { api, messageFor } from '#lib/api.ts';
	import { count, when } from '#lib/format.ts';

	// What the daily tidy last removed. Said in rows per kind of
	// history, so "it ran" and "it had nothing to do" read differently.
	type Swept = { what: string; rows: number };
	type TidyStatus = { at: string | null; swept?: Swept[]; error?: string };

	let status = $state<TidyStatus | null>(null);
	let error = $state('');

	$effect(() => {
		api
			.get<TidyStatus>('/api/maintenance/tidy')
			.then((s) => (status = s))
			.catch((err) => (error = messageFor(err, 'Could not read what the tidy last did.')));
	});

	const removed = $derived((status?.swept ?? []).filter((s) => s.rows > 0));
	const total = $derived(removed.reduce((n, s) => n + s.rows, 0));
</script>

{#if error}
	<p class="fs-form-error" role="alert">{error}</p>
{:else if status}
	<p class="muted">
		{#if !status.at}
			The first tidy runs soon after the server starts, then once a day.
		{:else if total === 0}
			Last tidied {when(status.at)}: nothing was old enough to remove.
		{:else}
			Last tidied {when(status.at)}: removed {removed
				.map((s) => `${count(s.rows, 'row')} of ${s.what}`)
				.join(', ')}.
		{/if}
	</p>
	{#if status.error}
		<Notice tone="warn">{status.error} The rest was tidied, and it is tried again tomorrow.</Notice>
	{/if}
{/if}

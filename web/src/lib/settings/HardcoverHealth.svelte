<script lang="ts">
	import StatusChip from '#lib/StatusChip.svelte';
	import { api, messageFor } from '#lib/api.ts';
	import { count } from '#lib/format.ts';

	// How Hardcover is going for this server: how much of the
	// shelf Hardcover can name, and how sending to readers' accounts is going.
	// COUNTS ONLY. What a reader read is theirs, on their Account page; the
	// admin sees that sends are failing, never whose.
	type Coverage = {
		total: number;
		linked: number;
		with_edition: number;
		unmatched: number;
		ambiguous: number;
		unchecked: number;
		sync?: {
			readers: number;
			relink: number;
			paused: number;
			pending: number;
			sent_week: number;
			failed_week: number;
			progress_week: number;
			progress_held: number;
		};
	};

	let cov = $state<Coverage | null>(null);
	let error = $state('');

	async function load() {
		error = '';
		try {
			cov = await api.get<Coverage>('/api/providers/hardcover/coverage');
		} catch (err) {
			error = messageFor(err, 'Could not read how Hardcover is going.');
		}
	}
	void load();
</script>

<div class="health">
	{#if error}
		<p class="fs-form-error">{error}</p>
	{:else if cov}
		<p>
			<strong>{cov.linked}</strong> of {cov.total} books are matched to a Hardcover book,
			{cov.with_edition} to the exact edition.
			{#if cov.unmatched + cov.ambiguous > 0}
				{cov.unmatched} found nothing and {cov.ambiguous} matched more than one.
			{/if}
			{#if cov.unchecked > 0}{cov.unchecked} not looked up yet.{/if}
		</p>
		{#if cov.sync}
			{@const s = cov.sync}
			{#if s.readers === 0}
				<p class="muted">No reader has linked their Hardcover yet.</p>
			{:else}
				<p class="fs-facts">
					<span>{count(s.readers, 'reader')} linked</span>
					{#if s.paused > 0}<span>{s.paused} with sending off</span>{/if}
					{#if s.relink > 0}
						<StatusChip tone="warn">{s.relink} need to link again</StatusChip>
					{/if}
				</p>
				<p class="fs-facts">
					<span>This week: {s.sent_week} sent, {s.progress_week} progress updates</span>
					{#if s.pending > 0}<span>{s.pending} waiting</span>{/if}
					{#if s.failed_week > 0}
						<StatusChip tone="error">{s.failed_week} failed</StatusChip>
					{/if}
					{#if s.progress_held > 0}<span>{s.progress_held} progress not sent</span>{/if}
				</p>
			{/if}
		{/if}
	{/if}
</div>

<style>
	.health {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
		padding: var(--fs-space-3);
	}
	p {
		margin: 0;
	}
</style>

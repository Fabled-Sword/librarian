<script lang="ts">
	import AutoLoad from '#lib/AutoLoad.svelte';
	import Notice from '#lib/Notice.svelte';
	import { when } from '#lib/format.ts';
	import BookRow from '#lib/BookRow.svelte';
	import { bookHref } from '#lib/links.ts';
	import GhostRows from '#lib/GhostRows.svelte';
	import StatusChip, { type Tone } from '#lib/StatusChip.svelte';
	import { api, messageFor, type Page } from '#lib/api.ts';
	import { Paged } from '#lib/paged.svelte.ts';
	import { beat, bookCover } from '#lib/stagger.ts';

	// WHAT WAS SENT TO THIS READER'S HARDCOVER: each status, newest
	// first, with what Hardcover said, and a way to send a failed one again.
	// Theirs alone — the server reads only their own sends. Progress is a
	// position rather than a history, so only the books whose progress
	// did not go are listed, under the sends.
	//
	// Pausing is the switch above, on the account card: off drops what had not
	// gone, and a retry never sends while it is off.

	type Send = {
		id: string;
		edition_id: string;
		title: string;
		status: 'reading' | 'read' | 'did_not_finish' | '';
		state: 'pending' | 'sent' | 'unchanged' | 'skipped' | 'failed';
		result?: string;
		attempts: number;
		queued_at: string;
		done_at?: string;
		retryable: boolean;
	};
	type Progress = {
		edition_id: string;
		title: string;
		result: string;
		waiting: boolean;
	};
	// The ledger's page: the sends, with what is waiting beside them.
	type LedgerPage = Page<Send> & {
		failed?: number;
		pending?: number;
		progress?: Progress[];
	};

	const STATUS: Record<string, string> = {
		reading: 'Currently reading',
		read: 'Read',
		did_not_finish: 'Did not finish'
	};

	/** Where a send stands, in words, and how loudly. */
	const STATE: Record<Send['state'], { label: string; tone: Tone }> = {
		pending: { label: 'Waiting', tone: 'busy' },
		sent: { label: 'Sent', tone: 'ok' },
		unchanged: { label: 'Already on Hardcover', tone: 'ok' },
		skipped: { label: 'Not sent', tone: 'neutral' },
		failed: { label: 'Failed', tone: 'error' }
	};

	// The sends, paged (Paged), with what is waiting beside them: the counts
	// and the progress that did not go come with the first page, and a reload
	// is the only thing that moves them.
	class Ledger extends Paged<Send, LedgerPage> {
		progress = $state<Progress[]>([]);
		failed = $state(0);
		pending = $state(0);

		protected failure = {
			first: 'Could not read what was sent to Hardcover.',
			more: 'Could not read more of what was sent.'
		};

		protected url(cursor: string): string {
			const base = '/api/account/hardcover/ledger';
			return cursor ? `${base}?cursor=${encodeURIComponent(cursor)}` : base;
		}

		protected took(page: LedgerPage, first: boolean) {
			if (!first) return;
			this.failed = page.failed ?? 0;
			this.pending = page.pending ?? 0;
			this.progress = page.progress ?? [];
		}
	}

	const ledger = new Ledger();
	void ledger.load();
	let writeError = $state('');
	let working = $state<Record<string, boolean>>({});

	// A retry reloads rather than patching: the new send sits at the top and
	// the counts move, and the server knows both.
	async function retry(key: string, path: string) {
		if (working[key]) return;
		working = { ...working, [key]: true };
		writeError = '';
		try {
			await api.post(path);
			await ledger.load();
		} catch (err) {
			writeError = messageFor(err, 'Could not send that again.');
		} finally {
			const { [key]: _done, ...rest } = working;
			working = rest;
		}
	}
</script>

<section class="fs-stack fs-card" aria-labelledby="hc-ledger">
	<h2 id="hc-ledger" class="fs-name">Sent to Hardcover</h2>
	<p class="muted">
		What was sent, newest first, and what Hardcover said.
		{#if ledger.failed > 0}{ledger.failed} failed and can be sent again.{/if}
		{#if ledger.pending > 0}{ledger.pending} waiting to go.{/if}
	</p>

	{#if writeError}
		<p class="fs-form-error" role="alert">{writeError}</p>
	{/if}

	{#if ledger.loading}
		<GhostRows count={2} label="Reading what was sent" />
	{:else if ledger.error}
		<Notice tone="error" role="alert">
			{ledger.error}
			{#snippet action()}
				<button class="fs-btn fs-btn--ghost" onclick={() => ledger.load()}>Try again</button>
			{/snippet}
		</Notice>
	{:else}
		{#if ledger.progress.length > 0}
			<h3 class="fs-name">Progress not sent</h3>
			<ul class="fs-list fs-list--tight">
				{#each ledger.progress as p, index (p.edition_id)}
					<BookRow
						cover={bookCover(p.edition_id)}
						title={p.title || 'Untitled'}
						href={bookHref(p.edition_id)}
						beat={beat(index)}
					>
						{#snippet facts()}
							<StatusChip tone={p.waiting ? 'busy' : 'neutral'}
								>{p.waiting ? 'Waiting' : 'Not sent'}</StatusChip
							>
						{/snippet}
						{#snippet actions()}
							{#if !p.waiting}
								<button
									class="fs-btn fs-btn--ghost fs-btn--compact"
									disabled={working[`p:${p.edition_id}`]}
									onclick={() =>
										retry(
											`p:${p.edition_id}`,
											`/api/account/hardcover/progress/${encodeURIComponent(p.edition_id)}/retry`
										)}
								>
									{working[`p:${p.edition_id}`] ? 'Sending…' : 'Send again'}
								</button>
							{/if}
						{/snippet}
						<p class="said muted">{p.result}</p>
					</BookRow>
				{/each}
			</ul>
		{/if}

		{#if ledger.items.length === 0}
			<p class="muted">Nothing has been sent yet. Start a book and it will be.</p>
		{:else}
			<ul class="fs-list fs-list--tight">
				{#each ledger.items as s, index (s.id)}
					<BookRow
						cover={bookCover(s.edition_id)}
						title={s.title || 'Untitled'}
						href={bookHref(s.edition_id)}
						beat={beat(index)}
					>
						{#snippet facts()}
							<StatusChip tone={STATE[s.state]?.tone ?? 'neutral'}
								>{STATE[s.state]?.label ?? s.state}</StatusChip
							>
							{#if STATUS[s.status]}<span>{STATUS[s.status]}</span>{/if}
							<span>{when(s.done_at ?? s.queued_at)}</span>
							{#if s.attempts > 1}<span>tried {s.attempts} times</span>{/if}
						{/snippet}
						{#snippet actions()}
							{#if s.retryable}
								<button
									class="fs-btn fs-btn--compact"
									disabled={working[s.id]}
									onclick={() =>
										retry(s.id, `/api/account/hardcover/ledger/${encodeURIComponent(s.id)}/retry`)}
								>
									{working[s.id] ? 'Sending…' : 'Send again'}
								</button>
							{/if}
						{/snippet}
						{#if s.result}
							<!-- Hardcover's own words on a failure; why, on a wait. -->
							<p class="said muted" class:fs-tone--error={s.state === 'failed'}>{s.result}</p>
						{/if}
					</BookRow>
				{/each}
			</ul>
			<AutoLoad list={ledger} what="more of what was sent" />
		{/if}
	{/if}
</section>

<style>
	h2,
	h3,
	p {
		margin: 0;
	}
	.said {
		overflow-wrap: anywhere;
	}
</style>

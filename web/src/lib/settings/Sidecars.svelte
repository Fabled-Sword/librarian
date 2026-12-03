<script lang="ts">
	// SIDECARS, in Settings → Maintenance: the library describing itself on
	// disk, and reading that back after a move to a new server.
	import HowThisWorks from '#lib/HowThisWorks.svelte';
	import ScrollRegion from '#lib/ScrollRegion.svelte';
	import { api, messageFor } from '#lib/api.ts';
	import { count } from '#lib/format.ts';

	// Named once, so the sentence below and the server cannot drift apart about
	// what the file is called.
	const SIDECAR = 'metadata.opf';

	// THE SIDECAR PASS, so this data survives a migration without Librarian
	// still being up.
	//
	// Its own control, because it is the answer to a question asked at a moment
	// a person chooses — before a migration — and because the number it reports
	// is the reassurance: on a library already described, nothing is written.
	type SidecarRefusal = { edition_id: string; why: string; failed?: boolean };
	type SidecarSummary = {
		books: number;
		wrote: number;
		unchanged: number;
		skipped: number;
		failed: number;
		refusals?: SidecarRefusal[];
	};

	let describing = $state(false);
	let described = $state<SidecarSummary | null>(null);
	let describeError = $state('');

	async function describe() {
		describing = true;
		describeError = '';
		try {
			described = await api.post<SidecarSummary>('/api/sidecars', {});
		} catch (err) {
			describeError = messageFor(err, 'The books could not be described.');
		} finally {
			describing = false;
		}
	}

	// READING THEM BACK, to fill in what the scan built: after a library moves
	// to a new server, the schedule scans it from its tags, and this puts back
	// what each sidecar remembers onto the book the scan found. A check first,
	// which changes nothing, then the press.
	type AdoptBook = {
		dir: string;
		title: string;
		outcome: 'adopted' | 'matched' | 'refused';
		why?: string;
		failed?: boolean;
	};
	type AdoptReport = {
		applied: boolean;
		sidecars: number;
		adopted: number;
		matched: number;
		refused: number;
		not_ours: number;
		books?: AdoptBook[];
	};

	let adopting = $state(false);
	let adoption = $state<AdoptReport | null>(null);
	let adoptError = $state('');

	async function adopt(apply: boolean) {
		adopting = true;
		adoptError = '';
		try {
			// Long both ways: each reads the file beside every book on the shelf.
			adoption = apply
				? await api.postLong<AdoptReport>('/api/sidecars/adopt', {})
				: await api.getLong<AdoptReport>('/api/sidecars/adopt');
		} catch (err) {
			adoptError = messageFor(err, 'The books’ own files could not be read back.');
		} finally {
			adopting = false;
		}
	}
</script>

<section class="fs-stack fs-stack--4" aria-labelledby="maintenance-sidecars">
	<h3 id="maintenance-sidecars">Sidecars</h3>
	<div class="fs-stack fs-stack--2">
		<p class="fs-name">The books describe themselves</p>
		<p class="muted">
			Writes a Calibre-style <code>{SIDECAR}</code> beside each book that has none, holding what the catalogue
			knows about it. One another program wrote is kept: only what it lacks is added.
		</p>
		<HowThisWorks>
			Calibre, Audiobookshelf and other tools read its title, authors, narrators, series and
			identifiers. It also holds the other names an author answers to, and every file with its
			content hash. It is a copy, never a source: the catalogue stays the only authority, and this
			is how the library can still be read if Fabled Librarian is not running. A <code
				>{SIDECAR}</code
			>
			another program wrote stays that program's: nothing in it is changed or removed, and a missing narrator,
			identifier, series or description is added beside what is there. A folder two books share gets none.
		</HowThisWorks>
		<div class="acts">
			<button class="fs-btn fs-btn--ghost" disabled={describing} onclick={describe}>
				{describing ? 'Describing…' : 'Describe every book'}
			</button>
			{#if described}
				<!-- WROTE IS THE NUMBER THAT MEANS SOMETHING. Pressing this twice on an
				     unchanged library writes nothing, so a second press reporting zero
				     is the tree agreeing with the catalogue rather than a failure. -->
				<p class="result" role="status">
					{described.wrote} written · {described.unchanged} already correct{described.skipped
						? ` · ${described.skipped} not ready`
						: ''}{described.failed ? ` · ${described.failed} failed` : ''}
				</p>
			{/if}
		</div>
		{#if describeError}
			<p class="fs-form-error" role="alert">{describeError}</p>
		{/if}
		{#if described && described.refusals && described.refusals.length > 0}
			<!-- NAMED, not counted: "12 not ready" without saying which cannot be
			     acted on. -->
			<ScrollRegion label="Books that were not described">
				<ul class="snags" aria-label="Books that were not described">
					{#each described.refusals as snag (snag.edition_id)}
						<li class:bad={snag.failed}>{snag.why}</li>
					{/each}
				</ul>
			</ScrollRegion>
		{/if}
	</div>

	<div class="fs-stack fs-stack--2">
		<p class="fs-name">Restore from the files beside each book</p>
		<p class="muted">
			After moving a library to a new server, puts back what each book’s <code>{SIDECAR}</code>
			remembers onto the book the scan found.
		</p>
		<HowThisWorks>
			It restores corrections and locked fields, the other names an author goes by, series,
			identifiers, and which files make up each book. Files are matched by their content, not their
			names, so a renamed or moved book still matches. A book someone has already corrected here is
			left as it is. Run it once the library has been scanned.
		</HowThisWorks>
		<div class="acts">
			{#if adoption && !adoption.applied && adoption.adopted > 0}
				<button class="fs-btn" disabled={adopting} onclick={() => adopt(true)}>
					{adopting ? 'Restoring…' : `Restore ${count(adoption.adopted, 'book')}`}
				</button>
			{:else}
				<button class="fs-btn fs-btn--ghost" disabled={adopting} onclick={() => adopt(false)}>
					{adopting ? 'Reading…' : 'Check what they would restore'}
				</button>
			{/if}
			{#if adoption}
				<p class="result" role="status">
					{adoption.applied ? 'Restored' : 'Would restore'}
					{adoption.adopted} · {adoption.matched} already match{adoption.refused
						? ` · ${adoption.refused} left as they are`
						: ''}{adoption.not_ours ? ` · ${adoption.not_ours} not ours` : ''}
				</p>
			{/if}
		</div>
		{#if adoptError}
			<p class="fs-form-error" role="alert">{adoptError}</p>
		{/if}
		{#if adoption && adoption.books && adoption.books.length > 0}
			<ScrollRegion label="Books the files describe">
				<ul class="snags" aria-label="Books the files describe">
					{#each adoption.books as book (book.dir)}
						<li class:bad={book.failed}>
							<span class="fs-name">{book.title || book.dir}</span>
							— {book.outcome === 'adopted'
								? adoption.applied
									? 'restored'
									: 'would be restored'
								: book.why}
						</li>
					{/each}
				</ul>
			</ScrollRegion>
		{/if}
	</div>
</section>

<style>
	.acts {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--fs-space-3);
	}
	.result {
		margin: 0;
		font-size: var(--fs-size-body-sm);
		font-variant-numeric: tabular-nums;
		color: var(--fs-text-secondary);
	}
	.snags {
		list-style: none;
		margin: 0;
		padding: 0;
		font-size: var(--fs-size-body-sm);
		max-width: var(--fs-layout-prose);
	}
	.snags li {
		padding: var(--fs-space-2) 0;
		border-top: var(--fs-border);
		color: var(--fs-text-secondary);
	}
	/* A failure is a person's problem to look at; a book that is simply not
	   catalogued yet is not. They must not read as the same line. */
	.snags li.bad {
		color: var(--fs-text-primary);
		border-left: var(--fs-border-mark-width) solid var(--fs-error);
		padding-left: var(--fs-space-3);
	}
</style>

<script lang="ts">
	import EmptyState from './EmptyState.svelte';
	import ConfirmInline from './ConfirmInline.svelte';
	import HowThisWorks from './HowThisWorks.svelte';
	import Notice from './Notice.svelte';
	// "These two rows are one person."
	//
	// WHY THIS IS A HUMAN CONTROL AND NOT A PASS. `people` has no unique
	// constraint on a name and must not get one: two different people share a
	// name often enough that the constraint would make them unrepresentable. So
	// one human can become two rows, and nothing in a name can say when that has
	// happened: `Mark Twain` and `Samuel L. Clemens` are
	// one man and share not a single word, while every pair of rows that DOES
	// share a word (Edgar Wallace / Talbot Mundy, Bram Stoker / Edward Bellamy) is two
	// different people. A rule would be all false positives and would still miss
	// the real one.
	//
	// So the merge is decided here, by the person who knows, and the page's job
	// is to make sure they are deciding with both names in front of them. The
	// one join made without a person is on the provider's own word — Hardcover
	// listing the exact name as the author's pen name — and this is also
	// where each of those can be taken apart.
	import { searchAuthors, type CatalogueAuthor, type JoinedName } from '#lib/authors.svelte.ts';
	import { messageFor } from '#lib/api.ts';

	type Props = {
		/** The author this page shows — the row that SURVIVES. */
		keepID: string;
		keepName: string;
		/** Spellings already retired into this row, so they are not offered again. */
		aliases: string[];
		/**
		 * The aliases the enrichment run joined by itself, because this author's
		 * Hardcover record lists that exact name. Each can be taken apart.
		 */
		joined: JoinedName[];
		/** Make a joined name its own author again. */
		onUndoJoin: (joinID: string) => Promise<boolean>;
		busy: boolean;
		/**
		 * Spellings the last merge could not keep, because a third author already
		 * answers to them. The merge still landed.
		 */
		unrecorded: string[];
		onMerge: (retireID: string, name: string) => Promise<boolean>;
		/** Correct how this author's name is written; the server locks it. */
		onRename: (name: string) => Promise<boolean>;
	};
	let {
		keepID,
		keepName,
		aliases,
		joined,
		busy,
		unrecorded,
		onMerge,
		onRename,
		onUndoJoin
	}: Props = $props();

	// HOW THE NAME IS WRITTEN, beside the merge because it is the same question
	// asked of one entry instead of two: "Guy De Maupassant" is one person, one row,
	// with the capital a folder or a file gave it. No provider knows him, so no
	// lookup will ever correct it, and a person has to be able to.
	let renaming = $state(false);
	let spelling = $state('');

	function startRename() {
		spelling = keepName;
		renaming = true;
	}

	async function saveRename() {
		const name = spelling.trim();
		if (name === '' || name === keepName) {
			renaming = false;
			return;
		}
		if (await onRename(name)) renaming = false;
	}

	let open = $state(false);
	let query = $state('');
	let hits = $state<CatalogueAuthor[]>([]);
	let searching = $state(false);
	let searchError = $state('');
	let chosen = $state<CatalogueAuthor | null>(null);
	// Which name the one remaining row is called. Defaults to this page's,
	// because that is the row the reader navigated to and the least surprising
	// outcome of pressing a button on it.
	let keepWhich = $state<'mine' | 'theirs'>('mine');

	// DEBOUNCED, and the timer is cleared on every keystroke rather than left to
	// fire: a request per character would put four answers in flight for
	// "Grif" and render whichever came back last, which is not necessarily the
	// one for what is now in the box. The generation counter below is the other
	// half of that — the debounce reduces the races, it does not remove them.
	let timer: ReturnType<typeof setTimeout> | undefined;
	let generation = 0;

	function look(value: string) {
		query = value;
		chosen = null;
		clearTimeout(timer);
		const gen = ++generation;
		if (value.trim() === '') {
			hits = [];
			searching = false;
			searchError = '';
			return;
		}
		searching = true;
		timer = setTimeout(async () => {
			try {
				const found = await searchAuthors(value);
				if (gen !== generation) return;
				// THIS AUTHOR IS NEVER AN OPTION. The server refuses a row merged
				// into itself, but offering it and then showing an error is a worse
				// way to say so than not offering it.
				hits = found.filter((a) => a.id !== keepID);
				searchError = '';
			} catch (err) {
				if (gen !== generation) return;
				searchError = messageFor(err, 'Could not search for authors.');
				hits = [];
			} finally {
				if (gen === generation) searching = false;
			}
		}, 250);
	}

	async function run() {
		if (!chosen) return;
		const name = keepWhich === 'theirs' ? chosen.name : keepName;
		if (await onMerge(chosen.id, name)) {
			// Closed on success, because the panel's question has been answered and
			// the header above it now shows the result.
			open = false;
			query = '';
			hits = [];
			chosen = null;
			keepWhich = 'mine';
		}
	}
</script>

<section class="fs-card merge">
	<header class="head">
		<h2>This author's name</h2>
	</header>
	<p class="muted blurb">
		Correct how the name is written, and it stays that way whatever a metadata lookup says.
	</p>
	<HowThisWorks label="When to join two authors">
		A pen name, a legal name or a bad sidecar can leave one author in the catalogue twice, splitting
		their books between two pages; joining them moves everything onto this one.
	</HowThisWorks>

	{#if !renaming}
		<button class="fs-btn fs-btn--ghost rename-open" disabled={busy} onclick={startRename}>
			Correct the spelling
		</button>
	{:else}
		<div class="rename">
			<label class="find" for="rename-name">How this author's name is written</label>
			<input
				id="rename-name"
				class="fs-input"
				type="text"
				autocomplete="off"
				bind:value={spelling}
			/>
			<div class="acts">
				<button class="fs-btn" disabled={busy || spelling.trim() === ''} onclick={saveRename}>
					{busy ? 'Saving…' : 'Save the name'}
				</button>
				<button class="fs-btn fs-btn--ghost" disabled={busy} onclick={() => (renaming = false)}>
					Cancel
				</button>
			</div>
		</div>
	{/if}

	{#if unrecorded.length > 0}
		<!-- NOT AN ERROR AND NOT SILENCE. The merge landed; what failed is the half
		     that stops it coming back, and only a third author holding the same
		     spelling can cause it. Saying so also points at the next merge to
		     make — that third entry is very likely this person too. -->
		<Notice tone="warn" role="status">
			{unrecorded.join(' and ')} could not be kept as another name for this author, because a different
			author is already found by it. A metadata lookup using it will not reach this author — joining that
			entry too would settle it.
		</Notice>
	{/if}

	{#if aliases.length > 0}
		<!-- SAID OUT LOUD. A merge that absorbed a name silently is how somebody
		     concludes an author has gone missing from the catalogue; naming the
		     spellings this row answers to is also the only evidence on screen
		     that a merge was ever performed. -->
		<div class="also">
			<span class="label fs-eyebrow">Also known as</span>
			<ul class="aka" aria-label="Other names this author is found by">
				{#each aliases as alias (alias)}
					<li>{alias}</li>
				{/each}
			</ul>
		</div>
	{/if}

	{#if joined.length > 0}
		<!-- JOINED WITHOUT ANYONE ASKING, so each says why and can be taken back.
		     The enrichment run joins a name only when this author's Hardcover
		     record lists it exactly; a person who knows better gets the
		     two authors back, and the run will not join them again. -->
		<div class="also">
			<span class="label fs-eyebrow">Joined automatically</span>
			<ul
				class="fs-list fs-list--tight joined"
				aria-label="Names joined to this author automatically"
			>
				{#each joined as j (j.id)}
					<li>
						<span
							><strong>{j.name}</strong> — Hardcover lists it as a pen name of {j.claimed_by}.</span
						>
						<button class="fs-btn fs-btn--ghost" disabled={busy} onclick={() => onUndoJoin(j.id)}>
							Make {j.name} a separate author
						</button>
					</li>
				{/each}
			</ul>
		</div>
	{/if}

	{#if !open}
		<button class="fs-btn fs-btn--ghost" onclick={() => (open = true)}>
			Join another author to this one
		</button>
	{:else}
		<label class="find" for="merge-search">The other entry for this author</label>
		<input
			id="merge-search"
			class="fs-input"
			type="search"
			autocomplete="off"
			placeholder="Their other name"
			value={query}
			oninput={(e) => look(e.currentTarget.value)}
		/>

		{#if searchError}
			<p class="fs-form-error" role="alert">{searchError}</p>
		{:else if searching}
			<p class="muted small">Searching…</p>
		{:else if query.trim() !== '' && hits.length === 0}
			<EmptyState compact>No other author matches that.</EmptyState>
		{/if}

		{#if hits.length > 0 && !chosen}
			<ul class="hits" aria-label="Authors matching that name">
				{#each hits as hit (hit.id)}
					<li>
						<span class="hit-name">{hit.name}</span>
						<span class="muted small hit-sort">{hit.sort_name}</span>
						<button class="fs-btn fs-btn--ghost small-btn" onclick={() => (chosen = hit)}>
							Choose
						</button>
					</li>
				{/each}
			</ul>
		{/if}

		{#if chosen}
			{@const other = chosen}
			<!-- NAMED IN FULL AND IRREVERSIBLE SAID PLAINLY. There is no undo to
			     offer: the retired row is deleted once its credits have moved. A
			     control with no undo has to be one you cannot press by accident. -->
			<div class="confirm">
				<ConfirmInline
					confirm="Join them"
					busyLabel="Joining…"
					cancel="Pick someone else"
					compact={false}
					{busy}
					onconfirm={run}
					oncancel={() => (chosen = null)}
				>
					<strong>{other.name}</strong> will be removed. Everything it is credited with moves to
					this author, and “{other.name}” is kept as another name this author is found by — so a
					metadata lookup using it will not build the duplicate again. This cannot be undone.
					{#snippet fields()}
						<!-- THE NAME IS ASKED FOR, not derived. Before the merge there are
						     two names to choose between; afterwards there is one row and no
						     rule is left that could pick. Usually the pen name wins — the
						     spine's name, not the legal one — but which of the two that is, is
						     exactly what only the person merging knows. -->
						<fieldset class="which">
							<legend class="fs-eyebrow">Afterwards, call this author</legend>
							<label>
								<input type="radio" name="merge-name" value="mine" bind:group={keepWhich} />
								{keepName}
							</label>
							<label>
								<input type="radio" name="merge-name" value="theirs" bind:group={keepWhich} />
								{other.name}
							</label>
						</fieldset>
					{/snippet}
				</ConfirmInline>
			</div>
		{/if}
	{/if}
</section>

<style>
	.merge {
		padding: var(--fs-space-5);
		margin-bottom: var(--fs-space-5);
	}
	.head {
		display: flex;
		align-items: baseline;
		gap: var(--fs-space-2);
	}
	h2 {
		font-size: var(--fs-size-h3);
	}
	.muted {
		color: var(--fs-text-secondary);
	}
	.small {
		font-size: var(--fs-size-body-sm);
	}
	.blurb {
		margin: var(--fs-space-1) 0 var(--fs-space-4);
		font-size: var(--fs-size-body-sm);
		max-width: var(--fs-layout-prose);
	}

	.also {
		margin: 0 0 var(--fs-space-4);
	}
	.label {
		display: block;
		margin-bottom: var(--fs-space-2);
	}
	.aka {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-2);
	}
	.aka li {
		padding: var(--fs-space-1) var(--fs-space-3);
		border: var(--fs-border);
		border-radius: var(--fs-radius-pill);
		background: var(--fs-surface-hover);
		font-size: var(--fs-size-body-sm);
	}
	.joined li {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--fs-space-2) var(--fs-space-3);
		font-size: var(--fs-size-body-sm);
	}

	.rename-open,
	.rename {
		margin-bottom: var(--fs-space-4);
	}
	.rename .fs-input {
		max-width: var(--fs-layout-form);
		margin-bottom: var(--fs-space-2);
	}
	.find {
		display: block;
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
		margin-bottom: var(--fs-space-1);
	}
	#merge-search {
		max-width: var(--fs-layout-form);
	}

	.hits {
		list-style: none;
		margin: var(--fs-space-3) 0 0;
		padding: 0;
		max-width: var(--fs-layout-form);
	}
	.hits li {
		display: flex;
		align-items: center;
		gap: var(--fs-space-3);
		padding: var(--fs-space-2) 0;
		border-top: var(--fs-border);
	}
	.hit-name {
		flex: 1;
		min-width: 0;
	}
	.hit-sort {
		font-variant-numeric: tabular-nums;
	}
	.small-btn {
		flex: none;
	}

	.confirm {
		margin-top: var(--fs-space-4);
		max-width: var(--fs-layout-prose);
	}
	.which {
		border: 0;
		margin: 0;
		padding: 0;
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-2) var(--fs-space-5);
		align-items: center;
	}
	.which legend {
		padding: 0;
		margin-bottom: var(--fs-space-2);
	}
	.which label {
		display: inline-flex;
		align-items: center;
		gap: var(--fs-space-2);
	}
	/* The one thing on this panel that reports an outcome rather than offering a
	   choice, so it gets a ground of its own rather than the accent rule the
	   warning below uses — they must not read as the same kind of sentence. */

	/* The accent earns its place here and nowhere else on this panel: this is
	   the one sentence a reader must not skim. */
	.acts {
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-2);
	}
</style>

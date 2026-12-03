<script lang="ts">
	import ProgressBar from '#lib/ProgressBar.svelte';
	import type { ReaderEngine, SearchHit } from './engine';
	import Entry from './Entry.svelte';
	import './reader.css';
	import { plural } from '#lib/format.ts';

	// Searching the book: every match, a section at a time as
	// the search reaches it, each with the words around it, and a press goes
	// there. A new search abandons the one before.
	let { engine, ongo }: { engine: ReaderEngine; ongo: (at: string) => void } = $props();

	let query = $state('');
	let asked = $state('');
	let groups = $state<{ section: string; hits: SearchHit[] }[]>([]);
	let progress = $state<number | null>(null);
	/** Which search is current, so a superseded one stops adding results. */
	let run = 0;

	async function search(e: SubmitEvent) {
		e.preventDefault();
		const q = query.trim();
		const mine = ++run;
		engine.clearSearch();
		groups = [];
		asked = q;
		if (!q) {
			progress = null;
			return;
		}
		progress = 0;
		for await (const ev of engine.search(q)) {
			if (mine !== run) return;
			if ('progress' in ev) progress = ev.progress;
			else groups = [...groups, ev];
		}
		if (mine === run) progress = null;
	}

	const count = $derived(groups.reduce((n, g) => n + g.hits.length, 0));
</script>

<div class="search">
	<form role="search" onsubmit={search}>
		<label class="fs-sr" for="reader-search">Search this book</label>
		<input
			id="reader-search"
			class="fs-input"
			type="search"
			placeholder="Search this book"
			bind:value={query}
		/>
		<button class="fs-btn fs-btn--compact">Search</button>
	</form>

	{#if progress !== null}
		<ProgressBar value={progress * 100} label="Searching the book" />
	{/if}
	{#if asked && progress === null}
		<p class="muted" role="status">
			{count === 0
				? `Nothing in this book matches “${asked}”.`
				: `${count.toLocaleString()} ${plural(count, 'match', 'matches')}`}
		</p>
	{/if}

	{#each groups as g, i (i)}
		<section>
			{#if g.section}<h3>{g.section}</h3>{/if}
			<ol class="reader-list">
				{#each g.hits as hit, j (hit.at + j)}
					<li>
						<Entry small onclick={() => ongo(hit.at)}>
							…{hit.before}<mark>{hit.match}</mark>{hit.after}…
						</Entry>
					</li>
				{/each}
			</ol>
		</section>
	{/each}
</div>

<style>
	.search {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
		padding: var(--fs-space-2);
		overflow-y: auto;
	}
	form {
		display: flex;
		gap: var(--fs-space-2);
	}
	form .fs-input {
		flex: 1;
		min-width: 0;
	}
	h3 {
		margin: var(--fs-space-2) 0 var(--fs-space-1);
		font-size: var(--fs-size-label);
		color: var(--fs-text-secondary);
	}
	mark {
		background: var(--fs-accent-wash);
		color: var(--fs-text-primary);
	}
	p {
		margin: 0;
	}
</style>

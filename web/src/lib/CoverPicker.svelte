<script lang="ts">
	import { api, messageFor } from '#lib/api.ts';
	import Tick from '#lib/Tick.svelte';

	/** One image the scan found beside this book. */
	type CoverOption = {
		url: string;
		id: string;
		/** The filename it came from — "cover.jpg", "embedded:01 - One.mp3". */
		source: string;
		current: boolean;
		width?: number;
		height?: number;
	};

	let {
		bookID,
		title,
		onpick
	}: {
		bookID: string;
		title: string;
		/** Called with the chosen URL so the page's main art changes at once. */
		onpick: (url: string) => void;
	} = $props();

	let options = $state<CoverOption[]>([]);
	let error = $state('');
	// The id being written, so only the thumbnail actually being pressed goes
	// busy — a whole-strip spinner would hide the very images being compared.
	let saving = $state('');

	$effect(() => {
		let cancelled = false;
		(async () => {
			try {
				const res = await api.get<{ items: CoverOption[] }>(`/api/books/${bookID}/covers`);
				if (!cancelled) options = res.items ?? [];
			} catch {
				// Silent. A book whose alternatives cannot be listed still has
				// its cover, and an error bar over a feature the reader did not
				// ask for is worse than the feature quietly not appearing.
			}
		})();
		return () => {
			cancelled = true;
		};
	});

	// One image is not a choice. Most books have exactly one, and a picker
	// offering a single thumbnail beside the picture it is a copy of reads as a
	// bug — so the whole block is absent until there is something to decide.
	const hasChoice = $derived(options.length > 1);

	async function choose(opt: CoverOption) {
		if (opt.current || saving) return;
		saving = opt.id;
		error = '';
		try {
			await api.put(`/api/books/${bookID}/cover`, { asset_id: opt.id });
			// Rewritten locally rather than refetched: the server has just
			// told us it succeeded, and a second round trip would leave the
			// old cover on screen for as long as it took.
			options = options.map((o) => ({ ...o, current: o.id === opt.id }));
			onpick(opt.url);
		} catch (err) {
			error = messageFor(err, 'Could not change the cover.');
		} finally {
			saving = '';
		}
	}
</script>

{#if hasChoice}
	<section class="fs-section">
		<h2 class="fs-subhead">Cover</h2>
		<p class="why muted">
			Every picture found beside this book, and the catalogue's cover for it. The one you choose is
			kept — scans will not change it back.
		</p>

		{#if error}
			<p class="fs-form-error" role="alert">{error}</p>
		{/if}

		<ul>
			{#each options as opt (opt.id)}
				<li>
					<button
						type="button"
						class:on={opt.current}
						disabled={opt.current || saving !== ''}
						aria-pressed={opt.current}
						onclick={() => choose(opt)}
					>
						<img src={opt.url} alt="{opt.source}, a cover for {title}" loading="lazy" />
						{#if opt.current}
							<Tick size="sm" corner="end" />
						{/if}
					</button>
					<!-- The filename, not a friendly label. Two jackets of the same
					     book can be near-identical at thumbnail size, and where it
					     came from is the thing that actually tells them apart. -->
					<span class="src" title={opt.source}>{opt.source}</span>
				</li>
			{/each}
		</ul>
	</section>
{/if}

<style>
	.why {
		margin: var(--fs-space-1) 0 var(--fs-space-3);
	}
	ul {
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-3);
		list-style: none;
		margin: 0;
		padding: 0;
	}
	li {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
		width: 5.5rem;
	}
	button {
		position: relative;
		display: block;
		width: 100%;
		/* The same 2:3 well as everywhere else, so a square audiobook cover and
		   a tall ebook jacket are compared at one size rather than by which of
		   them happens to be bigger. */
		aspect-ratio: 2 / 3;
		padding: 0;
		overflow: hidden;
		border: var(--fs-border-mark-width) solid transparent;
		border-radius: var(--fs-radius-sm);
		background: var(--fs-surface-raised);
		cursor: pointer;
	}
	button:disabled {
		cursor: default;
	}
	button.on {
		border-color: var(--fs-accent);
	}
	button:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
	button img {
		width: 100%;
		height: 100%;
		object-fit: contain;
	}
	.src {
		font-size: var(--fs-size-tiny);
		color: var(--fs-text-secondary);
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
</style>

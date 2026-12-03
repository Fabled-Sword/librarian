<script lang="ts">
	import { afterNavigate, goto } from '$app/navigation';
	import GhostRows from '#lib/GhostRows.svelte';
	import { GROUP_LABELS, NavLookup, type NavOption } from '#lib/navsearch.svelte.ts';

	// THE ONE SEARCH, in the bar every page has. Typing lists what is on the
	// shelf: its books, their authors and their series. Enter opens the chosen
	// row, or the first.
	//
	// A COMBOBOX, not a menu: focus stays in the input while the arrows move
	// an active row (aria-activedescendant), so typing never stops to find
	// where the caret went.

	const lookup = new NavLookup();

	let text = $state('');
	let open = $state(false);
	// The chosen row by its id, so a section landing above it does not move
	// the choice onto another row.
	let activeId = $state('');
	let root = $state<HTMLElement | null>(null);

	const options = $derived(lookup.options);
	const active = $derived(options.findIndex((o) => o.id === activeId));

	function typed(value: string) {
		text = value;
		activeId = '';
		open = true;
		lookup.type(value);
	}

	function go(href: string) {
		open = false;
		activeId = '';
		void goto(href);
	}

	function submit() {
		if (!text.trim()) return;
		const chosen = active >= 0 ? options[active] : options[0];
		if (chosen) go(chosen.href);
	}

	function onKey(e: KeyboardEvent) {
		switch (e.key) {
			case 'ArrowDown':
				if (!options.length) return;
				e.preventDefault();
				open = true;
				activeId = options[(active + 1) % options.length].id;
				break;
			case 'ArrowUp':
				if (!options.length) return;
				e.preventDefault();
				open = true;
				activeId = options[active <= 0 ? options.length - 1 : active - 1].id;
				break;
			case 'Enter':
				e.preventDefault();
				submit();
				break;
			case 'Escape':
				if (open) {
					e.preventDefault();
					open = false;
					activeId = '';
				}
				break;
		}
	}

	// A click anywhere else closes it; listened for only while open.
	$effect(() => {
		if (!open) return;
		const away = (e: PointerEvent) => {
			if (root && !root.contains(e.target as Node)) open = false;
		};
		document.addEventListener('pointerdown', away);
		return () => document.removeEventListener('pointerdown', away);
	});

	// Arriving somewhere is the end of this search: the dropdown closes and
	// the words go.
	afterNavigate(({ shallow, type }) => {
		if (shallow && type === 'goto') return;

		open = false;
		activeId = '';
		text = '';
		lookup.clear();
	});

	/** Whether this row starts a group, so the group's heading goes above it. */
	function heads(i: number): boolean {
		const o = options[i];
		return i === 0 || options[i - 1].group !== o.group;
	}

	const optionID = (o: NavOption) => `nav-search-${o.id}`;
</script>

<div class="search" bind:this={root}>
	<input
		class="fs-input"
		type="search"
		role="combobox"
		aria-label="Search books, series and authors"
		aria-expanded={open && options.length > 0}
		aria-controls="nav-search-list"
		aria-autocomplete="list"
		aria-activedescendant={active >= 0 && options[active] ? optionID(options[active]) : undefined}
		autocomplete="off"
		placeholder="Search"
		value={text}
		oninput={(e) => typed(e.currentTarget.value)}
		onfocus={() => (open = text.trim() !== '')}
		onkeydown={onKey}
	/>

	<!-- Open from the first key, not from the first answer: the three lookups
	     take a moment, and a dropdown that appears only when they land reads
	     as a search that did nothing. Rows' outline until there are rows; the
	     last answer's rows, dimmed, until the newer one's first section lands;
	     then each section as its lookup answers. -->
	{#if open && (options.length > 0 || lookup.loading)}
		<div class="dropdown">
			{#if !options.length}
				<div class="waiting">
					<GhostRows count={3} flat label="Searching your library" />
				</div>
			{:else}
				{#if lookup.loading}
					<p class="searching fs-working" role="status">Searching…</p>
				{/if}
				<ul
					id="nav-search-list"
					class="options"
					class:stale={lookup.stale}
					role="listbox"
					aria-label="Matches"
					aria-busy={lookup.loading}
				>
					{#each options as o, i (o.id)}
						{#if heads(i)}
							<li class="group" role="presentation">{GROUP_LABELS[o.group]}</li>
						{/if}
						<li
							id={optionID(o)}
							role="option"
							aria-selected={i === active}
							class:active={i === active}
						>
							<!-- A real link, so a middle click opens it in a tab. -->
							<a
								href={o.href}
								tabindex="-1"
								onclick={(e) => {
									e.preventDefault();
									go(o.href);
								}}
							>
								<span class="label">{o.label}</span>
								{#if o.detail}<span class="detail">{o.detail}</span>{/if}
							</a>
						</li>
					{/each}
					{#if lookup.error}
						<li class="note" role="presentation">{lookup.error}</li>
					{/if}
				</ul>
			{/if}
		</div>
	{/if}
</div>

<style>
	.search {
		position: relative;
		flex: 0 1 18rem;
		min-width: 8rem;
	}
	.search input {
		width: 100%;
		box-sizing: border-box;
	}

	/* It floats above the page, which is where the house style allows a
	   shadow (components.css). */
	.dropdown {
		position: absolute;
		left: 0;
		right: 0;
		top: calc(100% + var(--fs-space-1));
		z-index: 11;
		min-width: 20rem;
		max-height: min(70vh, 32rem);
		overflow-y: auto;
		padding: var(--fs-space-1);
		background: var(--fs-surface-raised);
		border: var(--fs-border);
		border-radius: var(--fs-radius-md);
		box-shadow: var(--fs-shadow-3);
	}
	.options {
		margin: 0;
		padding: 0;
		list-style: none;
		transition: opacity var(--fs-dur-fast) var(--fs-ease);
	}
	/* The last answer's rows while a newer one is asked: still there to read
	   and to choose, but plainly not this answer. */
	.options.stale {
		opacity: 0.55;
	}
	.searching {
		margin: 0;
		padding: var(--fs-space-1) var(--fs-space-3);
		font-size: var(--fs-size-code, 0.75rem);
	}
	.waiting {
		padding: 0 var(--fs-space-3);
	}
	.group {
		padding: var(--fs-space-2) var(--fs-space-3) var(--fs-space-1);
		font-size: var(--fs-size-code, 0.75rem);
		color: var(--fs-text-secondary);
		text-transform: uppercase;
		letter-spacing: 0.04em;
	}
	[role='option'] a {
		display: flex;
		flex-direction: column;
		padding: var(--fs-space-2) var(--fs-space-3);
		border-radius: var(--fs-radius-sm);
		color: var(--fs-text-primary);
		text-decoration: none;
	}
	[role='option'] a:hover,
	[role='option'].active a {
		background: var(--fs-surface-hover);
	}
	.label {
		font-size: var(--fs-size-body-sm);
	}
	.detail {
		font-size: var(--fs-size-code, 0.75rem);
		color: var(--fs-text-secondary);
	}
	.note {
		padding: var(--fs-space-2) var(--fs-space-3);
		font-size: var(--fs-size-code, 0.75rem);
		color: var(--fs-text-secondary);
	}

	/* On a phone the search sits between the mark and your menu, taking
	   what they leave (Shell), and the dropdown takes the screen's width with
	   the page's own gutter. */
	@media (max-width: 600px) {
		.search {
			order: 2;
			flex: 1 1 0;
			min-width: 0;
		}
		.dropdown {
			position: fixed;
			left: var(--fs-space-4);
			right: var(--fs-space-4);
			top: var(--fl-header-height, 4rem);
			min-width: 0;
		}
	}
</style>

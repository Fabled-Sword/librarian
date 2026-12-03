<script lang="ts" module>
	/**
	 * The tab the address names, if it is one of these — the other half of
	 * `inURL`, read once as the page opens. Null when the address names none
	 * or names one this page does not draw, so each page keeps its own
	 * opening rule (Settings opens on Libraries, Inbox on the first tab with
	 * something in it). `param` names the query key, for a page that keeps
	 * its place under another name (Setup's `step`).
	 */
	export function tabFromURL<T extends string>(
		url: { readonly searchParams: { get(name: string): string | null } },
		ids: readonly T[],
		param = 'tab'
	): T | null {
		const tab = url.searchParams.get(param);
		return ids.find((id) => id === tab) ?? null;
	}
</script>

<script lang="ts" generics="T extends string">
	import { page } from '$app/state';
	import { goto } from '$app/navigation';

	// A row of tabs over one page. Buttons in a tablist, the
	// selected one marked, each with an optional count — the count is what
	// makes a tab worth pressing before it is pressed ("Needs you 3").
	//
	// The panel itself is the page's, so this holds none: it says which is
	// chosen and hands the choice back.
	//
	// ONE TABLIST, THE SAME KEYS on every page that has tabs. Tab reaches the
	// row once, on the chosen tab; the arrows, Home and End move along it; Enter
	// or Space chooses. Moving does not choose on its own ("manual activation"),
	// because a Settings panel loads its data as it opens, and arrowing past
	// five tabs should not fire five panels' requests.
	//
	// LINKS: tabs that are pages of their own (Library's Books, Authors,
	// Series), each with an address and pages beneath it. Drawn as the same row,
	// but as a nav of links rather than a tablist: each is a place to go, Back
	// returns from it, and the chosen one is the page you are on.
	//
	// VERTICAL: the same tablist as a rail down the side of a page
	// whose sections are many and long — Settings. Up and Down move along it.
	// Below 600px there is no side to put it on, so it becomes a picker; the
	// choice and the address behave the same either way.
	interface Tab {
		id: T;
		label: string;
		/** Absent while unknown, so a tab never claims a count it has not got. */
		count?: number | null;
		/** A tab that is a page: a link to it, rather than a panel of this one. */
		href?: string;
	}

	let {
		tabs,
		active,
		label,
		inURL = false,
		vertical = false,
		onSelect
	}: {
		tabs: Tab[];
		active: T;
		label: string;
		/**
		 * Keep the chosen tab in the address as `?tab=`, so a tab can be linked
		 * to and survives a reload. The page seeds itself with tabFromURL.
		 */
		inURL?: boolean;
		/** A rail down the side, and a picker on a phone. */
		vertical?: boolean;
		/** Called with the chosen tab; tabs that are links need none. */
		onSelect?: (id: T) => unknown;
	} = $props();

	const links = $derived(tabs.length > 0 && tabs.every((t) => t.href));

	let row = $state<HTMLDivElement | null>(null);

	function choose(id: T) {
		onSelect?.(id);
		if (!inURL) return;
		const url = new URL(page.url.href);
		url.searchParams.set('tab', id);
		// Replacing, so switching tabs does not fill the back button with an
		// entry per tab between the page you came from and the page you want
		// back. Shallow, so no page loads — and page.url does not follow it, so
		// the page holds the chosen tab in its own state and reads the address
		// only as it opens.
		goto(url, { shallow: true, replace: true });
	}

	function onkeydown(e: KeyboardEvent) {
		if (!row) return;
		const buttons = [...row.querySelectorAll<HTMLButtonElement>('[role="tab"]')];
		const at = buttons.indexOf(document.activeElement as HTMLButtonElement);
		if (at < 0) return;
		const next = vertical ? 'ArrowDown' : 'ArrowRight';
		const back = vertical ? 'ArrowUp' : 'ArrowLeft';
		const to =
			e.key === next
				? (at + 1) % buttons.length
				: e.key === back
					? (at - 1 + buttons.length) % buttons.length
					: e.key === 'Home'
						? 0
						: e.key === 'End'
							? buttons.length - 1
							: -1;
		if (to < 0) return;
		e.preventDefault();
		buttons[to].focus();
	}
</script>

{#snippet tally(tab: { count?: number | null })}
	{#if tab.count !== undefined && tab.count !== null}
		<span class="count">{tab.count}</span>
	{/if}
{/snippet}

{#if links}
	<nav class="tabs" aria-label={label}>
		{#each tabs as tab (tab.id)}
			<a
				class="tab"
				class:on={tab.id === active}
				href={tab.href}
				aria-current={tab.id === active ? 'page' : undefined}
			>
				{tab.label}
				{@render tally(tab)}
			</a>
		{/each}
	</nav>
{:else}
	{#if vertical}
		<label class="pick">
			<span class="fs-sr">{label}</span>
			<select class="fs-input" value={active} onchange={(e) => choose(e.currentTarget.value as T)}>
				{#each tabs as tab (tab.id)}
					<option value={tab.id}
						>{tab.label}{tab.count !== undefined && tab.count !== null
							? ` (${tab.count})`
							: ''}</option
					>
				{/each}
			</select>
		</label>
	{/if}
	<div
		class="tabs"
		class:vertical
		role="tablist"
		aria-label={label}
		aria-orientation={vertical ? 'vertical' : undefined}
		bind:this={row}
		{onkeydown}
		tabindex="-1"
	>
		{#each tabs as tab (tab.id)}
			<button
				type="button"
				role="tab"
				class="tab"
				class:on={tab.id === active}
				aria-selected={tab.id === active}
				tabindex={tab.id === active ? 0 : -1}
				onclick={() => choose(tab.id)}
			>
				{tab.label}
				{@render tally(tab)}
			</button>
		{/each}
	</div>
{/if}

<style>
	.tabs {
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-1);
		border-bottom: var(--fs-border);
	}
	.tab {
		display: inline-flex;
		align-items: center;
		gap: var(--fs-space-2);
		padding: var(--fs-space-2) var(--fs-space-3);
		border: 0;
		border-bottom: var(--fs-border-mark-width) solid transparent;
		margin-bottom: -1px;
		background: none;
		color: var(--fs-text-secondary);
		font: inherit;
		font-size: var(--fs-size-body-sm);
		white-space: nowrap;
		text-decoration: none;
		cursor: pointer;
	}
	.tab:hover {
		color: var(--fs-text-primary);
	}
	/* The accent marks the chosen tab and nothing else here — the rule the
	   nav follows. It is identity, not action. */
	.tab.on {
		color: var(--fs-text-primary);
		border-bottom-color: var(--fs-accent);
	}
	.tab:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
	/* The rail: the same tabs stacked, the accent down the chosen one's
	   edge instead of under it. */
	.tabs.vertical {
		flex-direction: column;
		flex-wrap: nowrap;
		gap: 0;
		border-bottom: 0;
		border-left: var(--fs-border);
	}
	.vertical .tab {
		justify-content: space-between;
		margin: 0 0 0 -1px;
		border-bottom: 0;
		border-left: var(--fs-border-mark-width) solid transparent;
		font-size: var(--fs-size-body);
		text-align: left;
		white-space: normal;
	}
	.vertical .tab.on {
		border-left-color: var(--fs-accent);
		background: var(--fs-surface-hover);
	}
	.pick {
		display: none;
	}
	@media (max-width: 600px) {
		.tabs.vertical {
			display: none;
		}
		.pick {
			display: block;
		}
		.pick select {
			width: 100%;
		}
	}
	.count {
		padding: 0 var(--fs-space-2);
		border-radius: var(--fs-radius-sm);
		background: var(--fs-surface-hover);
		color: var(--fs-text-secondary);
	}
</style>

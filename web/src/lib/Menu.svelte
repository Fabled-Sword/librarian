<script lang="ts" module>
	/** One entry: a link, or an action. A menu closes when one is chosen. */
	export type MenuItem = {
		label: string;
		href?: string;
		onselect?: () => void;
		disabled?: boolean;
	};
</script>

<script lang="ts">
	import type { Snippet } from 'svelte';

	// A BUTTON THAT OPENS A SHORT LIST, such as the username's menu. One of
	// these rather than one per place: the keyboard (arrows,
	// Home, End, Escape, Tab out), the focus that lands on the first item, and
	// the outside click that closes it are the same everywhere a menu is.
	//
	// look: 'button' is the house's ghost button; 'quiet' is a bare word in
	// a bar, as the username is.
	let {
		label,
		items,
		look = 'button',
		align = 'left',
		opens = 'down',
		trigger
	}: {
		/** The menu's name, said by the button and the list. */
		label: string;
		items: MenuItem[];
		look?: 'button' | 'quiet';
		/** Which edge of the button the list hangs from. */
		align?: 'left' | 'right';
		/** Which way the list opens: up for a menu in a bar at the foot of
		 *  the screen, where there is no room below (the player's). */
		opens?: 'down' | 'up';
		/** What the button shows, when it is not the label. */
		trigger?: Snippet;
	} = $props();

	const id = `menu-${Math.random().toString(36).slice(2)}`;
	let open = $state(false);
	let root = $state<HTMLElement | null>(null);
	let button = $state<HTMLButtonElement | null>(null);

	function entries(): HTMLElement[] {
		return root ? [...root.querySelectorAll<HTMLElement>('[role="menuitem"]')] : [];
	}

	function show(focusLast = false) {
		open = true;
		// After the menu renders, focus lands on an item, as a menu button's
		// does: the keyboard is inside the menu the moment it opens.
		queueMicrotask(() => {
			const list = entries();
			list[focusLast ? list.length - 1 : 0]?.focus();
		});
	}

	function close(refocus = true) {
		open = false;
		if (refocus) button?.focus();
	}

	function choose(item: MenuItem) {
		close(false);
		item.onselect?.();
	}

	function onButtonKey(e: KeyboardEvent) {
		if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
			e.preventDefault();
			show(e.key === 'ArrowUp');
		}
	}

	function onMenuKey(e: KeyboardEvent) {
		const list = entries();
		const at = list.indexOf(document.activeElement as HTMLElement);
		switch (e.key) {
			case 'Escape':
				e.preventDefault();
				close();
				break;
			case 'ArrowDown':
				e.preventDefault();
				list[(at + 1) % list.length]?.focus();
				break;
			case 'ArrowUp':
				e.preventDefault();
				list[(at - 1 + list.length) % list.length]?.focus();
				break;
			case 'Home':
				e.preventDefault();
				list[0]?.focus();
				break;
			case 'End':
				e.preventDefault();
				list[list.length - 1]?.focus();
				break;
			case 'Tab':
				// Leaving the menu by Tab closes it, without pulling focus back.
				close(false);
				break;
		}
	}

	// An outside click closes it. Listened for only while open, so a closed
	// menu costs the page nothing.
	$effect(() => {
		if (!open) return;
		const away = (e: PointerEvent) => {
			if (root && !root.contains(e.target as Node)) close(false);
		};
		document.addEventListener('pointerdown', away);
		return () => document.removeEventListener('pointerdown', away);
	});
</script>

<div class="menu" bind:this={root}>
	<button
		bind:this={button}
		class="trigger"
		class:fs-btn={look === 'button'}
		class:fs-btn--ghost={look === 'button'}
		class:quiet={look === 'quiet'}
		aria-haspopup="menu"
		aria-expanded={open}
		aria-controls={id}
		onclick={() => (open ? close() : show())}
		onkeydown={onButtonKey}
	>
		{#if trigger}{@render trigger()}{:else}{label}<span class="caret" aria-hidden="true">▾</span
			>{/if}
	</button>

	{#if open}
		<div
			{id}
			class="list"
			class:right={align === 'right'}
			class:up={opens === 'up'}
			role="menu"
			tabindex="-1"
			aria-label={label}
			onkeydown={onMenuKey}
		>
			{#each items as item (item.label)}
				{#if item.href}
					<a role="menuitem" tabindex="-1" href={item.href} onclick={() => close(false)}
						>{item.label}</a
					>
				{:else}
					<button
						role="menuitem"
						tabindex="-1"
						disabled={item.disabled}
						onclick={() => choose(item)}>{item.label}</button
					>
				{/if}
			{/each}
		</div>
	{/if}
</div>

<style>
	.menu {
		position: relative;
		display: inline-block;
	}
	.trigger {
		display: inline-flex;
		align-items: center;
		gap: var(--fs-space-1);
	}
	.caret {
		font-size: 0.8em;
		color: var(--fs-text-tertiary);
	}
	.quiet {
		padding: var(--fs-space-1) var(--fs-space-2);
		border: 1px solid transparent;
		border-radius: var(--fs-radius-md);
		background: none;
		color: var(--fs-text-secondary);
		font: inherit;
		font-size: var(--fs-size-body-sm);
		cursor: pointer;
	}
	.quiet:hover,
	.quiet[aria-expanded='true'] {
		color: var(--fs-text-primary);
		border-color: var(--fs-border-hover);
	}
	.quiet:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}

	/* It floats above the page, which is the one place the house style reaches
	   for a shadow (components.css). */
	.list {
		position: absolute;
		left: 0;
		top: calc(100% + var(--fs-space-1));
		z-index: 11;
		min-width: 12rem;
		display: flex;
		flex-direction: column;
		padding: var(--fs-space-1);
		background: var(--fs-surface-raised);
		border: var(--fs-border);
		border-radius: var(--fs-radius-md);
		box-shadow: var(--fs-shadow-3);
	}
	.list.right {
		left: auto;
		right: 0;
	}
	.list.up {
		top: auto;
		bottom: calc(100% + var(--fs-space-1));
	}
	.list a,
	.list button {
		display: block;
		width: 100%;
		text-align: left;
		padding: var(--fs-space-2) var(--fs-space-3);
		border: none;
		border-radius: var(--fs-radius-sm);
		background: none;
		color: var(--fs-text-primary);
		font: inherit;
		font-size: var(--fs-size-body-sm);
		text-decoration: none;
		white-space: nowrap;
		cursor: pointer;
	}
	.list a:hover,
	.list button:hover,
	.list a:focus-visible,
	.list button:focus-visible {
		background: var(--fs-surface-hover);
		outline: none;
	}
	.list button:disabled {
		color: var(--fs-text-secondary);
		cursor: default;
	}
</style>

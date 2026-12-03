<script lang="ts">
	import type { Look } from './look';

	// The reader's look, chosen in the reader and shown at once on the page.
	// Saved by the reader (Reader.svelte), not here: this only says what was
	// picked. A book drawn as printed (fixed: a PDF) keeps its own type and
	// spacing, so only the theme, the width and the flow are offered for it.
	//
	// The page curl is the Android host's (docs/reader-bridge.md): offered
	// only when a host that can draw it says so, and kept by the host, since
	// it is the host that turns the page with it.
	let {
		look,
		fixed = false,
		onchange,
		curl,
		oncurl
	}: {
		look: Look;
		fixed?: boolean;
		onchange: (next: Look) => void;
		/** Whether the host curls the page; undefined when there is no host that can. */
		curl?: boolean;
		oncurl?: (on: boolean) => void;
	} = $props();

	const set = <K extends keyof Look>(key: K, value: Look[K]) => onchange({ ...look, [key]: value });

	const SIZE_STEP = 10;

	/** Every choice but the size, which steps rather than picks. */
	type Choice = Exclude<keyof Look, 'size'>;
	/** A choice as its <select> sends it: line spacing is the one number. */
	const pick = (key: Choice, raw: string) =>
		onchange({ ...look, [key]: key === 'line_height' ? Number(raw) : raw });
</script>

{#snippet choice(id: string, key: Choice, label: string, options: [string, string][])}
	<div class="fs-field">
		<label for={id}>{label}</label>
		<select
			{id}
			class="fs-input"
			value={String(look[key])}
			onchange={(e) => pick(key, e.currentTarget.value)}
		>
			{#each options as [value, text] (value)}
				<option {value}>{text}</option>
			{/each}
		</select>
	</div>
{/snippet}

<div class="look" role="group" aria-label="How the book looks">
	{@render choice('look-theme', 'theme', 'Theme', [
		['auto', 'Follow the device'],
		['light', 'Light'],
		['dark', 'Dark'],
		['contrast', 'Dark, high contrast']
	])}
	{#if fixed}
		<p class="muted fixed">A PDF keeps the type and spacing it was printed with.</p>
	{:else}
		{@render choice('look-font', 'font', 'Typeface', [
			['atkinson', 'Atkinson Hyperlegible'],
			['inter', 'Inter'],
			['lexend', 'Lexend'],
			['literata', 'Literata (serif)'],
			['book', "The book's own"]
		])}
		<div class="fs-field">
			<span id="look-size">Text size</span>
			<div class="stepper" role="group" aria-labelledby="look-size">
				<button
					class="fs-btn fs-btn--ghost fs-btn--compact"
					aria-label="Smaller text"
					disabled={look.size <= 50}
					onclick={() => set('size', look.size - SIZE_STEP)}>A−</button
				>
				<output>{look.size}%</output>
				<button
					class="fs-btn fs-btn--ghost fs-btn--compact"
					aria-label="Larger text"
					disabled={look.size >= 250}
					onclick={() => set('size', look.size + SIZE_STEP)}>A+</button
				>
			</div>
		</div>
		{@render choice('look-spacing', 'line_height', 'Line spacing', [
			['1.2', 'Tight'],
			['1.5', 'Normal'],
			['1.8', 'Loose'],
			['2.1', 'Very loose']
		])}
		{@render choice('look-letters', 'letter_spacing', 'Letter spacing', [
			['book', "The book's own"],
			['little', 'A little'],
			['more', 'More']
		])}
		{@render choice('look-words', 'word_spacing', 'Word spacing', [
			['book', 'Normal'],
			['wider', 'Wider']
		])}
		{@render choice('look-align', 'align', 'Lines', [
			['left', 'From the left edge'],
			['justify', 'Justified']
		])}
	{/if}
	{@render choice('look-margins', 'margins', 'Margins', [
		['narrow', 'Narrow'],
		['normal', 'Normal'],
		['wide', 'Wide']
	])}
	{@render choice('look-flow', 'flow', 'Reading', [
		['paginated', 'A page at a time'],
		['scrolled', 'Scrolling']
	])}
	{#if curl !== undefined && look.flow === 'paginated'}
		<div class="fs-field">
			<label for="look-turn">Turning a page</label>
			<select
				id="look-turn"
				class="fs-input"
				value={curl ? 'curl' : 'slide'}
				onchange={(e) => oncurl?.(e.currentTarget.value === 'curl')}
			>
				<option value="curl">Curl, like paper</option>
				<option value="slide">Slide</option>
			</select>
		</div>
	{/if}
</div>

<style>
	.look {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(10rem, 1fr));
		gap: var(--fs-space-3);
		padding: var(--fs-space-3) var(--fs-space-4);
		border-bottom: 1px solid var(--fs-border-color);
	}
	.stepper {
		display: flex;
		align-items: center;
		gap: var(--fs-space-2);
	}
	output {
		min-width: 3.5em;
		text-align: center;
	}
	.fixed {
		grid-column: 1 / -1;
		margin: 0;
	}
</style>

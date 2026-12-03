<script lang="ts">
	import type { Snippet } from 'svelte';
	import Fold from './Fold.svelte';

	/**
	 * The why behind a section, folded. A page says in one sentence
	 * what a section does; how it works, and why it works that way, is here
	 * for whoever asks — closed by default, so the page reads as controls
	 * rather than as a manual. Several settings sections opened with a
	 * 200–400 character paragraph that everyone had to read past every visit.
	 *
	 * The quiet Fold: one disclosure in the app, not two.
	 *
	 * Not for a warning. Anything a person must read before pressing a button
	 * stays in the open. For one setting's why, see HelpTip.
	 */
	let { label = 'How this works', children }: { label?: string; children: Snippet } = $props();
</script>

<Fold {label} quiet>{@render children()}</Fold>

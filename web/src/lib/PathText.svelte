<script lang="ts">
	import { relativeTo } from './paths';

	/**
	 * A path on disk, shown the way a person reads it: under its
	 * library's root when the page knows the root, since the root is the same
	 * on every line and the part after it is the part that differs.
	 *
	 * The whole path is never lost. It is the tooltip, and copying the text
	 * copies the whole path, because a path is copied to be pasted into a
	 * shell or a file manager, where only the whole one works.
	 *
	 * A path has no spaces to wrap at, so it breaks anywhere rather than
	 * pushing the page sideways.
	 */
	let { path, root = '' }: { path: string; root?: string } = $props();

	const shown = $derived(relativeTo(path, root));
	const under = $derived(shown !== path);

	function oncopy(e: ClipboardEvent) {
		if (!e.clipboardData) return;
		e.clipboardData.setData('text/plain', path);
		e.preventDefault();
	}
</script>

<code class="path fs-code-inline" title={path} {oncopy}
	>{#if under}<span class="root" aria-hidden="true">…/</span>{/if}{shown}</code
>

<style>
	.path {
		overflow-wrap: anywhere;
	}
	.root {
		color: var(--fs-text-tertiary);
	}
</style>

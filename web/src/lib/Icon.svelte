<script lang="ts" module>
	// The app's own line icons, drawn here rather than fetched: a
	// 24-unit square, stroked in the text's colour, so an icon follows the
	// theme and the button it sits in. Its meaning is the button's label —
	// an icon is always aria-hidden, and the button says what it does.
	const PATHS = {
		back: 'M15 5l-7 7 7 7',
		bookmark: 'M7 4h10v16l-5-4-5 4z',
		bookmarks: 'M9 3h10v15l-5-4-5 4zM5 7v14l4-3',
		contents: 'M9 6h11M9 12h11M9 18h11M4.5 6h.01M4.5 12h.01M4.5 18h.01',
		look: 'M3 19l5-13 5 13M5 14h6M14 19l3.5-9 3.5 9M15.2 16h4.6',
		search: 'M10.5 17a6.5 6.5 0 1 0 0-13 6.5 6.5 0 0 0 0 13zM15.5 15.5 20 20',
		close: 'M6 6l12 12M18 6 6 18',
		notes: 'M4 20h4L19 9l-4-4L4 16zM13 7l4 4M14 20h6',
		highlight: 'M14.5 4.5l5 5L11 18H6v-5zM6 18l-2.5 2.5M12.5 6.5l5 5M13 21h7',
		zoomIn: 'M10.5 17a6.5 6.5 0 1 0 0-13 6.5 6.5 0 0 0 0 13zM15.5 15.5 20 20M8 10.5h5M10.5 8v5',
		zoomOut: 'M10.5 17a6.5 6.5 0 1 0 0-13 6.5 6.5 0 0 0 0 13zM15.5 15.5 20 20M8 10.5h5',
		fit: 'M4 9V4h5M15 4h5v5M20 15v5h-5M9 20H4v-5',
		person: 'M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM4.5 20c.8-3.5 3.8-5.5 7.5-5.5s6.7 2 7.5 5.5',
		plus: 'M12 5v14M5 12h14',
		minus: 'M5 12h14'
	} as const;

	export type IconName = keyof typeof PATHS;
</script>

<script lang="ts">
	let { name, filled = false }: { name: IconName; filled?: boolean } = $props();
</script>

<svg class="icon" class:filled viewBox="0 0 24 24" aria-hidden="true" focusable="false">
	<path d={PATHS[name]} />
</svg>

<style>
	.icon {
		width: 1.25rem;
		height: 1.25rem;
		flex: none;
		fill: none;
		stroke: currentColor;
		stroke-width: 1.75;
		stroke-linecap: round;
		stroke-linejoin: round;
	}
	.filled {
		fill: currentColor;
	}
</style>

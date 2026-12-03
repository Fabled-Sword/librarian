/**
 * Publish an element's height as a CSS custom property on `:root`.
 *
 * Two bars need this and they need it for the same reason: they are taken out
 * of the flow (the player is `fixed`, the header is `sticky`) so they cover
 * whatever is behind them, and the layout has to reserve or offset by exactly
 * as much space as they take. MEASURED rather than assumed, because both grow
 * — the player wraps to two rows on a narrow screen, the header's wordmark
 * reflows — and a constant would be wrong on precisely the screens where the
 * covered content is hardest to reach.
 *
 * Returns the teardown, so a Svelte `$effect` can hand it straight back: the
 * observer is disconnected AND the property removed, because a stale
 * `--fl-player-height` left on `:root` reserves space for a player that is no
 * longer there.
 */
export function publishHeight(el: HTMLElement, property: string): () => void {
	const root = document.documentElement;
	const publish = () => root.style.setProperty(property, `${el.offsetHeight}px`);
	publish();
	const observer = new ResizeObserver(publish);
	observer.observe(el);
	return () => {
		observer.disconnect();
		root.style.removeProperty(property);
	};
}

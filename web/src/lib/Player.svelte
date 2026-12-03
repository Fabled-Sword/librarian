<script lang="ts">
	import { clock, player, quality } from './player.svelte';
	import { publishHeight } from './measure';
	import Cover from './Cover.svelte';
	import { bookHref } from '#lib/links.ts';
	import Menu from './Menu.svelte';
	import { silenceSkippable } from './silence';
	import { SLEEP_MINUTES } from './sleep';

	const SPEEDS = [0.8, 1, 1.2, 1.5, 1.75, 2];
	// Where the browser cannot listen to its own audio there is no control,
	// rather than one that does nothing — and no More menu, since skip-silence
	// is all it holds.
	const canSkipSilence = silenceSkippable();

	// Skip-silence is in the More menu rather than on the bar, since it is
	// rarely needed. The entry says what pressing it will do.
	const moreItems = $derived([
		{
			label: player.skipSilence ? 'Stop skipping silence' : 'Skip silence',
			onselect: () => player.setSkipSilence(!player.skipSilence)
		}
	]);

	// The sleep menu's value: a countdown shows as its own entry, the minutes
	// left, so the bar says what is set without being opened (as the phone's
	// caption under its moon does).
	const sleepValue = $derived(
		player.sleep.kind === 'at' ? 'at' : player.sleep.kind === 'chapter' ? 'chapter' : 'off'
	);

	function chooseSleep(value: string) {
		if (value === 'chapter') player.sleepAtChapterEnd();
		else if (value !== 'at') player.sleepIn(Number(value) || 0);
	}

	// The scrubber is bound to a local value while it is being dragged, so the
	// thumb does not fight the timeupdate stream. Committed on release.
	let dragging = $state(false);
	let dragValue = $state(0);
	const shown = $derived(dragging ? dragValue : player.position);

	function commit() {
		dragging = false;
		player.seek(dragValue);
	}

	// The bar is fixed, so it sits ON TOP of the last row of whatever is
	// behind it. It publishes its own height and the layout reserves that
	// much — measured rather than assumed, because the bar wraps to two rows
	// on a narrow screen and a constant would be wrong on exactly the devices
	// where the bottom of the page is hardest to reach.
	let bar = $state<HTMLElement | null>(null);
	$effect(() => (bar ? publishHeight(bar, '--fl-player-height') : undefined));

	// The last save has to survive the document going away, which is the one
	// the listener notices losing.
	$effect(() => {
		const flush = () => void player.flush();
		window.addEventListener('pagehide', flush);
		return () => window.removeEventListener('pagehide', flush);
	});

	// Keyboard transport, but never while someone is typing in the search box.
	$effect(() => {
		function onKey(e: KeyboardEvent) {
			if (!player.book) return;
			const el = e.target as HTMLElement | null;
			if (el && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' || el.isContentEditable))
				return;
			if (e.key === ' ') {
				e.preventDefault();
				player.toggle();
			} else if (e.key === 'ArrowLeft') {
				player.skip(-15);
			} else if (e.key === 'ArrowRight') {
				player.skip(30);
			}
		}
		window.addEventListener('keydown', onKey);
		return () => window.removeEventListener('keydown', onKey);
	});
</script>

{#if player.book}
	<div class="bar" bind:this={bar} role="region" aria-label="Player">
		<div class="rail" style="--played: {player.progressPct}%" aria-hidden="true"></div>

		<div class="inner">
			<a class="what" href={bookHref(player.book.id)}>
				<Cover src={player.book.cover_url ?? ''} />
				<span class="text">
					<span class="fs-name">{player.book.title}</span>
					<span class="muted">
						{[player.chapter?.title, quality(player.track)].filter(Boolean).join(' · ')}
					</span>
				</span>
			</a>

			<div class="transport">
				<button class="icon" onclick={() => player.jumpChapter(-1)} aria-label="Previous chapter">
					<svg viewBox="0 0 16 16"><path d="M12 3 6 8l6 5V3zM4 3v10" /></svg>
				</button>
				<button class="icon" onclick={() => player.skip(-15)} aria-label="Back 15 seconds">
					<svg viewBox="0 0 16 16"><path d="M8 3a5 5 0 1 1-4.6 3M3 2v3.5h3.5" /></svg>
				</button>

				<button
					class="icon play"
					onclick={() => player.toggle()}
					aria-label={player.playing ? 'Pause' : 'Play'}
				>
					{#if player.playing}
						<svg viewBox="0 0 16 16" class="filled"
							><rect x="4" y="3" width="3" height="10" /><rect
								x="9"
								y="3"
								width="3"
								height="10"
							/></svg
						>
					{:else}
						<svg viewBox="0 0 16 16" class="filled"><path d="M5 3l8 5-8 5z" /></svg>
					{/if}
				</button>

				<button class="icon" onclick={() => player.skip(30)} aria-label="Forward 30 seconds">
					<svg viewBox="0 0 16 16"><path d="M8 3a5 5 0 1 0 4.6 3M13 2v3.5H9.5" /></svg>
				</button>
				<button class="icon" onclick={() => player.jumpChapter(1)} aria-label="Next chapter">
					<svg viewBox="0 0 16 16"><path d="M4 3l6 5-6 5V3zM12 3v10" /></svg>
				</button>
			</div>

			<div class="scrub">
				<span class="time">{clock(shown)}</span>
				<input
					type="range"
					min="0"
					max={player.total || 1}
					step="1"
					value={shown}
					oninput={(e) => {
						dragging = true;
						dragValue = Number(e.currentTarget.value);
					}}
					onchange={commit}
					aria-label="Position in the book"
				/>
				<span class="time">{clock(player.total)}</span>
			</div>

			<label class="speed">
				<span class="fs-sr">Speed</span>
				<select
					value={String(player.speed)}
					onchange={(e) => player.setSpeed(Number(e.currentTarget.value))}
				>
					{#each SPEEDS as s (s)}
						<option value={String(s)}>{s}×</option>
					{/each}
				</select>
			</label>

			<label class="speed sleep" class:on={player.sleep.kind !== 'off'}>
				<svg viewBox="0 0 16 16" aria-hidden="true"
					><path d="M13 9.5A5.5 5.5 0 0 1 6.5 3a5.5 5.5 0 1 0 6.5 6.5z" /></svg
				>
				<span class="fs-sr">Sleep timer</span>
				<select value={sleepValue} onchange={(e) => chooseSleep(e.currentTarget.value)}>
					{#if player.sleep.kind === 'at'}
						<option value="at">{player.sleepMinutes} min left</option>
					{/if}
					<option value="off">Off</option>
					{#each SLEEP_MINUTES as m (m)}
						<option value={String(m)}>{m} min</option>
					{/each}
					{#if player.chapters.length > 0}
						<option value="chapter">End of chapter</option>
					{/if}
				</select>
			</label>

			{#if canSkipSilence}
				<Menu label="More" items={moreItems} look="quiet" align="right" opens="up">
					{#snippet trigger()}
						<svg class="dots" viewBox="0 0 16 16" aria-hidden="true"
							><circle cx="3.5" cy="8" r="1.25" /><circle cx="8" cy="8" r="1.25" /><circle
								cx="12.5"
								cy="8"
								r="1.25"
							/></svg
						>
						<span class="fs-sr">More</span>
					{/snippet}
				</Menu>
			{/if}

			<button class="icon close" onclick={() => player.close()} aria-label="Close the player">
				<svg viewBox="0 0 16 16"><path d="M4 4l8 8M12 4l-8 8" /></svg>
			</button>
		</div>

		{#if player.error}
			<p class="fs-form-error placement" role="alert">{player.error}</p>
		{/if}
	</div>
{/if}

<style>
	.bar {
		position: fixed;
		left: 0;
		right: 0;
		bottom: 0;
		z-index: 20;
		/* OPAQUE, and it must stay that way: this sits over the shelf, and a
		   translucent bar with book covers showing through it is unreadable at
		   exactly the moment you are trying to read the title of what is
		   playing. The colour must be a token that exists: an undefined custom
		   property resolves to nothing and the background silently vanishes,
		   which tokens.test.ts checks for. */
		background: var(--fs-surface-raised);
		border-top: var(--fs-border);
		/* The bar sits above content on a phone, where the viewport is short
		   and the last row of the grid would otherwise be unreachable. The
		   layout adds matching padding. */
		padding-bottom: env(safe-area-inset-bottom, 0);
	}
	/* Progress as a hairline across the whole bar rather than only inside the
	   scrubber: it is readable from across a room, which is where you are when
	   you are listening. */
	.rail {
		height: 2px;
		background: linear-gradient(
			to right,
			var(--fs-accent) 0 var(--played),
			var(--fs-border-color) var(--played) 100%
		);
	}
	.inner {
		display: flex;
		align-items: center;
		gap: var(--fs-space-4);
		padding: var(--fs-space-3) var(--fs-space-4);
		flex-wrap: wrap;
	}
	.what {
		display: flex;
		align-items: center;
		gap: var(--fs-space-3);
		min-width: 0;
		flex: 1 1 12rem;
		text-decoration: none;
		color: inherit;
		/* The bar's cover is smaller than a row's. */
		--fs-layout-thumb: 2.5rem;
	}
	.text {
		display: flex;
		flex-direction: column;
		min-width: 0;
	}
	.text span {
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
		font-size: var(--fs-size-body-sm);
	}
	.transport {
		display: flex;
		align-items: center;
		gap: var(--fs-space-1);
		flex: none;
	}
	.icon {
		display: flex;
		align-items: center;
		justify-content: center;
		background: none;
		border: none;
		padding: var(--fs-space-2);
		border-radius: var(--fs-radius-pill);
		cursor: pointer;
		color: var(--fs-text-secondary);
	}
	.icon:hover {
		color: var(--fs-text-primary);
		background: var(--fs-surface-hover);
	}
	.icon:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
	}
	.icon svg {
		width: 1rem;
		height: 1rem;
		fill: none;
		stroke: currentColor;
		stroke-width: 1.5;
		stroke-linecap: round;
		stroke-linejoin: round;
	}
	.icon svg.filled {
		fill: currentColor;
		stroke: none;
	}
	.dots {
		width: 1rem;
		height: 1rem;
		fill: currentColor;
	}
	.play {
		color: var(--fs-text-primary);
	}
	.play svg {
		width: 1.25rem;
		height: 1.25rem;
	}
	.scrub {
		display: flex;
		align-items: center;
		gap: var(--fs-space-3);
		flex: 2 1 16rem;
		min-width: 0;
	}
	.scrub input {
		flex: 1;
		min-width: 0;
		accent-color: var(--fs-accent);
	}
	.time {
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
		font-variant-numeric: tabular-nums;
		flex: none;
	}
	.sleep {
		display: flex;
		align-items: center;
		gap: var(--fs-space-1);
		color: var(--fs-text-secondary);
	}
	.sleep.on {
		color: var(--fs-text-primary);
	}
	.sleep svg {
		width: 1rem;
		height: 1rem;
		fill: none;
		stroke: currentColor;
		stroke-width: 1.5;
		stroke-linejoin: round;
	}
	.speed select {
		background: var(--fs-surface-hover);
		color: var(--fs-text-primary);
		border: var(--fs-border);
		border-radius: var(--fs-radius-sm);
		font: inherit;
		font-size: var(--fs-size-body-sm);
		padding: var(--fs-space-1) var(--fs-space-2);
	}
	/* Placement only. The colour and weight come from the global
	   .fs-form-error, which this deliberately does not restate. */
	.placement {
		margin: 0;
		padding: 0 var(--fs-space-4) var(--fs-space-3);
	}
</style>

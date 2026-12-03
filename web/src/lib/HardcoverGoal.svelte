<script lang="ts">
	import { onMount } from 'svelte';
	import { api, messageFor } from '#lib/api.ts';
	import ProgressBar from '#lib/ProgressBar.svelte';
	import { plural } from '#lib/format.ts';

	// Their Hardcover reading goal, read live from Hardcover when the
	// page opens. A book finished here already counts toward it, through the
	// status sync; this only shows it. A sign-in that may not read goals is
	// told how to allow it.
	type Goal = {
		id: number;
		goal: number;
		/** book | page | hour, as Hardcover counts it. */
		metric: string;
		progress: number;
		start_date: string;
		end_date: string;
		description: string;
		state: string;
	};

	let goals = $state<Goal[] | null>(null);
	let unavailable = $state('');
	let error = $state('');

	onMount(async () => {
		try {
			const r = await api.get<{ goals: Goal[]; unavailable?: string }>(
				'/api/account/hardcover/goals'
			);
			goals = r.goals;
			unavailable = r.unavailable ?? '';
		} catch (err) {
			error = messageFor(err, 'Could not read your reading goal.');
		}
	});

	const UNITS: Record<string, [string, string]> = {
		book: ['book', 'books'],
		page: ['page', 'pages'],
		hour: ['hour', 'hours']
	};

	/** "13 of 30 books". */
	function goalLine(g: Goal): string {
		const [one, many] = UNITS[g.metric] ?? [g.metric, g.metric];
		const done = Math.floor(g.progress);
		return `${done.toLocaleString()} of ${g.goal.toLocaleString()} ${plural(g.goal, one, many)}`;
	}

	function until(date: string): string {
		const d = new Date(`${date}T00:00:00`);
		return Number.isNaN(d.getTime())
			? date
			: d.toLocaleDateString(undefined, { day: 'numeric', month: 'long', year: 'numeric' });
	}
</script>

<div class="fs-stack">
	{#if error}
		<p class="fs-form-error" role="alert">{error}</p>
	{:else if goals && goals.length > 0}
		{#each goals as g (g.id)}
			<div class="fs-stack fs-stack--1">
				<p class="fs-name">{g.description || 'Reading goal'}</p>
				<ProgressBar value={g.progress} max={g.goal} label={g.description || 'Reading goal'} />
				<p class="muted">
					{goalLine(g)}{g.progress >= g.goal ? ' — done' : ''} · until {until(g.end_date)}
				</p>
			</div>
		{/each}
	{:else if unavailable}
		<p class="muted">{unavailable}</p>
	{:else if goals}
		<p class="muted">You have no reading goal on Hardcover.</p>
	{/if}
</div>

<style>
	p {
		margin: 0;
	}
</style>

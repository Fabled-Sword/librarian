<script lang="ts">
	import EmptyState from '#lib/EmptyState.svelte';
	import StatusChip from '#lib/StatusChip.svelte';
	import ConfirmInline from '#lib/ConfirmInline.svelte';
	import HowThisWorks from '#lib/HowThisWorks.svelte';
	import HelpTip from '#lib/HelpTip.svelte';
	import ScrollRegion from '#lib/ScrollRegion.svelte';
	import PathText from '#lib/PathText.svelte';
	import { bookHref } from '#lib/links.ts';
	import { api, messageFor } from '#lib/api.ts';
	import { plural } from '#lib/format.ts';
	import type {
		IntegrityActionResult,
		IntegrityBook,
		IntegrityCheck,
		IntegrityReport
	} from './types';

	let report = $state<IntegrityReport | null>(null);
	let checking = $state(true);
	let error = $state('');

	// Said outright rather than left to a column of zeros, because a column of
	// zeros looks the same as a report that quietly came back empty.
	//
	// Only DEFECTS can make the report unclean. A housekeeping check reports a
	// fact about the disk — a library's files are often filed under more than
	// one folder name — so counting those here would make this sentence
	// unreachable for ever and teach the reader to ignore the page.
	const clean = $derived(
		report !== null && report.checks.every((c) => c.housekeeping || c.count === 0)
	);

	async function check() {
		checking = true;
		error = '';
		try {
			report = await api.get<IntegrityReport>('/api/maintenance/integrity');
		} catch (err) {
			error = messageFor(err, 'Could not run the catalogue checks.');
		} finally {
			// As in Resource: a failed check must leave the
			// button usable, not stuck on "Checking…".
			checking = false;
		}
	}

	// On mount. The tab only mounts when it is opened, so this is "when the
	// operator comes to look", which is the only time the answer is wanted.
	$effect(() => {
		void check();
	});

	// A CHECK'S ACTION, two steps: the press, then a confirm that says
	// exactly what will and will not go. One press: a reader's place in a copy
	// that goes is set aside, not a reason to keep the copy.
	let confirming = $state(''); // the check key whose confirm is open
	let acting = $state(false);
	let said = $state<Record<string, IntegrityActionResult>>({});
	let actionError = $state('');

	async function act(c: IntegrityCheck) {
		if (!c.action) return;
		acting = true;
		actionError = '';
		try {
			// Long: every file is checked on disk before anything goes.
			said[c.key] = await api.postLong<IntegrityActionResult>(c.action.endpoint, {});
			confirming = '';
			await check();
		} catch (err) {
			actionError = messageFor(err, 'That did not go through.');
		} finally {
			acting = false;
		}
	}

	// EACH CHECK IS ONE LINE UNTIL ASKED: its name, its number and what can be
	// done about it. The findings are for the one check somebody is working
	// through, and five open lists would push Scans and everything below them
	// off the page.
	let shown = $state<Record<string, boolean>>({});

	function hasMore(c: IntegrityCheck) {
		return c.findings.length > 0 || c.hidden > 0 || unlisted(c) > 0;
	}

	function title(b: IntegrityBook) {
		return b.title || 'Untitled book';
	}

	// Beyond the fifty the server lists. Kept apart from `hidden` because the
	// two ask for different things: one is fixed by working down the list, the
	// other by being given access to a library.
	function unlisted(c: IntegrityCheck) {
		return c.count - c.hidden - c.findings.length;
	}
</script>

<div class="fs-stack fs-card">
	<div class="head">
		<h3>Catalogue checks</h3>
		<button class="fs-btn fs-btn--ghost" onclick={check} disabled={checking}>
			{checking ? 'Checking…' : 'Check again'}
		</button>
	</div>
	<p class="muted">Each of these should find nothing; a book listed is a defect.</p>
	<HowThisWorks label="How these checks work">
		Most of these look for something the scanner should never leave behind, so their number should
		be zero — and erasing the catalogue below rebuilds it from the files on disk. The ones marked
		<em>housekeeping</em> are different: they report a fact about what is on disk, so a number there is
		not a fault and nothing is deleted for you.
	</HowThisWorks>

	{#if error}
		<p class="fs-form-error" role="alert">{error}</p>
	{:else if report}
		{#if clean}
			<EmptyState compact>Nothing wrong found.</EmptyState>
		{/if}
		<ul class="list">
			{#each report.checks as c (c.key)}
				<li class="fs-stack fs-stack--1">
					<div class="row">
						<span class="fs-name">
							{c.name}
							<HelpTip label={c.name}>{c.means}</HelpTip>
							{#if c.housekeeping}<span class="kind"><StatusChip>housekeeping</StatusChip></span
								>{/if}
						</span>
						<span class="count" class:found={c.count > 0 && !c.housekeeping}
							>{c.count.toLocaleString()}</span
						>
						{#if hasMore(c)}
							<button
								class="fs-btn fs-btn--ghost fs-btn--compact"
								aria-label="{shown[c.key] ? 'Hide' : 'Show'} what “{c.name}” found"
								aria-expanded={shown[c.key] ?? false}
								aria-controls="findings-{c.key}"
								onclick={() => (shown[c.key] = !shown[c.key])}
							>
								{shown[c.key] ? 'Hide' : 'Show'}
							</button>
						{/if}
						{#if c.action && confirming !== c.key}
							<button
								class="fs-btn fs-btn--ghost fs-btn--compact"
								onclick={() => (confirming = c.key)}
							>
								{c.action.label}
							</button>
						{/if}
					</div>
					{#if shown[c.key]}
						<div id="findings-{c.key}" class="fs-stack fs-stack--1">
							{#if c.findings.length}
								<ScrollRegion label="Findings: {c.name}">
									<ul class="findings">
										{#each c.findings as finding}
											<li>
												{#if finding.paths?.length}
													<!-- The subject is the DISK, so the paths are the finding.
													     A title cannot say which two folders hold one file, and
													     going to look at them is the whole action. -->
													{#each finding.paths as p, i}
														{#if i}<span class="muted"> and </span>{/if}<PathText path={p} />
													{/each}
													{#if finding.note}
														<!-- What the path alone cannot say: a file still on disk
														     is not missing at all, and a file no book holds cannot
														     be found from any book page. -->
														<span class="note">{finding.note}</span>
													{/if}
												{:else}
													{#each finding.books as b, i (b.id)}
														{#if i}<span class="muted"> and </span>{/if}
														{#if b.has_page}
															<a href={bookHref(b.id)}>{title(b)}</a>
														{:else}
															<span>{title(b)}</span>
														{/if}
														<span class="muted"> in {b.library}</span>
													{/each}
												{/if}
											</li>
										{/each}
									</ul>
								</ScrollRegion>
							{/if}
							{#if c.hidden}
								<p class="muted">
									Of these, {c.hidden.toLocaleString()}
									{plural(c.hidden, 'is in a library', 'are in libraries')} you have no access to.
								</p>
							{/if}
							{#if unlisted(c) > 0}
								<p class="muted">{unlisted(c).toLocaleString()} more not listed.</p>
							{/if}
						</div>
					{/if}
					{#if said[c.key]}
						<p class="fs-name" role="status">{said[c.key].said}</p>
					{/if}
					{#if c.action && confirming === c.key}
						<ConfirmInline
							confirm="Yes, forget them"
							busyLabel="Checking the files…"
							cancel="Keep them"
							busy={acting}
							onconfirm={() => act(c)}
							oncancel={() => (confirming = '')}
						>
							{c.action.confirm}
						</ConfirmInline>
					{/if}
					{#if actionError && confirming === c.key}
						<p class="fs-form-error" role="alert">{actionError}</p>
					{/if}
				</li>
			{/each}
		</ul>
	{:else}
		<p class="muted">Checking…</p>
	{/if}
</div>

<style>
	.head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--fs-space-3);
	}
	p {
		margin: 0;
		font-size: var(--fs-size-body-sm);
		line-height: var(--fs-leading-body);
	}
	.list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-4);
	}
	.row {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--fs-space-2) var(--fs-space-3);
	}
	.row .fs-name {
		flex: 1 1 14rem;
	}
	.count {
		font-family: var(--fs-font-mono);
		font-variant-numeric: tabular-nums;
	}
	/* The error colour only above zero, and never on housekeeping. A zero is
	   the healthy answer, and colouring it — or colouring a number that can
	   never reach zero — would teach the eye to skip the colour. */
	.count.found {
		color: var(--fs-error);
	}
	/* Quiet on purpose. It qualifies the number beside it rather than
	   announcing itself. */
	.kind {
		margin-left: var(--fs-space-2);
		font-weight: var(--fs-weight-regular);
	}
	.findings {
		margin: var(--fs-space-1) 0 0;
		padding-left: var(--fs-space-4);
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
		font-size: var(--fs-size-body-sm);
	}
	.note {
		display: block;
		color: var(--fs-text-secondary);
	}
</style>

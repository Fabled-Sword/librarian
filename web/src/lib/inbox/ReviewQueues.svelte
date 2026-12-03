<script lang="ts">
	import { verdictLabel } from '#lib/signals.ts';
	import EmptyState from '#lib/EmptyState.svelte';
	import BookRow from '#lib/BookRow.svelte';
	import { bookHref } from '#lib/links.ts';
	import ReadAgain from '#lib/ReadAgain.svelte';
	import Cover from '#lib/Cover.svelte';
	import GhostRows from '#lib/GhostRows.svelte';
	import PathText from '#lib/PathText.svelte';
	import ScrollRegion from '#lib/ScrollRegion.svelte';
	import ReviewSection from './ReviewSection.svelte';
	import PartAnswer from './PartAnswer.svelte';
	import { byFolder } from '#lib/paths.ts';
	import { beat, bookCover, entityCover } from '#lib/stagger.ts';
	import {
		GROUPING_ANSWERS,
		QUEUE_TITLES,
		RELATIONS,
		Review,
		alertEvidence,
		alertGroup,
		alertHeadline,
		alertMessage,
		corroboration,
		doubt,
		evidenceRows,
		findings,
		relationLabel,
		signalLabel,
		type QueueName,
		type ReviewAlert,
		type ReviewPair
	} from '#lib/review.svelte.ts';
	import { confidence, fileSize, mediumLabel, runtime } from '#lib/format.ts';

	const review = new Review();

	// Which grouping's files are open, and the chosen answer per pair. Held
	// here rather than on the store: they are what this screen is showing, not
	// facts about the queue.
	let openFiles = $state<Record<string, boolean>>({});
	let openChecks = $state<Record<string, boolean>>({});
	let choice = $state<Record<string, { resolution: string; keep: string }>>({});

	// What the last "This is a different book" on a card did, once the card has gone.
	let reread = $state('');

	/** The groupings by their doubt, and the alerts by what each says (findings). */
	const byReason = $derived(findings(review.groupings, (g) => doubt(g.signals).headline));
	const alertsByKind = $derived(findings(review.alerts, alertGroup));

	$effect(() => {
		void review.load();
	});

	function toggleFiles(id: string) {
		openFiles[id] = !openFiles[id];
		if (openFiles[id]) void review.showFiles(id);
	}

	// PURE. An earlier version seeded the map with `choice[p.id] ??= …` inside
	// the template, which mutates $state during render — Svelte 5 rejects that
	// as state_unsafe_mutation, and it fails at RUNTIME rather than at build,
	// so nothing would have caught it before the operator did.
	//
	// The default is what the engine proposed, keeping the LEFT side, which is
	// the lower id rather than a judgement. For part_of the survivor is the
	// half that comes first and only a person knows which that is, so the
	// choice is always on screen rather than defaulted out of sight.
	function pick(p: ReviewPair): { resolution: string; keep: string } {
		return choice[p.id] ?? { resolution: p.proposed, keep: p.left.grouping_id };
	}

	function setResolution(p: ReviewPair, resolution: string) {
		choice[p.id] = { ...pick(p), resolution };
	}

	function setKeep(p: ReviewPair, keep: string) {
		choice[p.id] = { ...pick(p), keep };
	}

	/**
	 * THE INDEX: the queue's sections — and the reasons
	 * inside "Is this one book?" — were something they "didn't even know to
	 * look for". Each with its count, sticky, and a click away.
	 */
	function anchor(headline: string): string {
		return (
			'why-' +
			headline
				.toLowerCase()
				.replace(/[^a-z0-9]+/g, '-')
				.replace(/^-|-$/g, '')
		);
	}

	/** The queues in the order the page shows them. */
	const QUEUES: QueueName[] = ['groupings', 'pairs', 'flags', 'alerts'];

	const sections = $derived.by(() => {
		const within: Partial<Record<QueueName, { id: string; label: string; count: number }[]>> = {
			groupings: byReason.map((g) => ({
				id: anchor(g.headline),
				label: g.headline,
				count: g.items.length
			})),
			alerts: alertsByKind.map((g) => ({
				id: anchor('look ' + g.headline),
				label: g.headline,
				count: g.items.length
			}))
		};
		const out: { id: string; label: string; count: number; sub?: boolean }[] = [];
		for (const q of QUEUES) {
			if (review[q].length === 0) continue;
			out.push({ id: `review-${q}`, label: QUEUE_TITLES[q], count: review.outstanding(q) });
			for (const sub of within[q] ?? []) out.push({ ...sub, sub: true });
		}
		return out;
	});

	function jump(e: MouseEvent, id: string) {
		const target = document.getElementById(id);
		// No target, or no smooth scroll to offer: the link's own #anchor does it.
		if (!target || typeof target.scrollIntoView !== 'function') return;
		e.preventDefault();
		target.scrollIntoView({ behavior: 'smooth', block: 'start' });
	}

	function totalRuntime(id: string): string {
		const files = review.files[id];
		if (!files?.length) return '';
		const total = files.reduce((n, f) => n + (f.duration_seconds ?? 0), 0);
		return runtime(Math.round(total));
	}
</script>

<!-- A finding, once, above the cards that share it — sticky, with its count.
     Repeating it per card is what made 72 rows unreadable. -->
{#snippet reasonHead(id: string, headline: string, n: number)}
	<h3 class="reason" {id}>
		{headline}
		<span class="muted">{n}</span>
	</h3>
{/snippet}

<!-- What the engine weighed, label beside value; nothing when it weighed nothing. -->
{#snippet evidence(rows: { label: string; value: string }[])}
	{#if rows.length > 0}
		<dl class="evidence">
			{#each rows as row (row.label)}
				<dt>{row.label}</dt>
				<dd>{row.value}</dd>
			{/each}
		</dl>
	{/if}
{/snippet}

<!-- The Inbox's Review tab: the page around it owns the heading and
     the count. Resolved is always on offer, empty queue or not: "what happened
     to that alert?" is most often asked once the queue has been cleared. -->
<p class="resolved-link"><a href="/inbox/resolved">Resolved alerts</a></p>

<!-- STICKY, under the app header. This queue is a long list of cards and a
     refusal is reported once, at the top: pressing "Move it" on the fortieth
     card and being told "a scan is running over one of these folders" put that
     sentence a full screen above where the operator was looking, which reads
     as a button that did nothing. -->
{#if review.error}
	<p class="fs-form-error banner" role="alert">{review.error}</p>
{/if}

{#if review.loading}
	<GhostRows count={4} cover label="Loading the review queue" />
{:else if review.isEmpty}
	<EmptyState title="Nothing to decide">
		The scanner was confident about everything it found. This is the normal state — the queue fills
		only when a book is ambiguous.
		{#snippet action()}
			<a href="/inbox/resolved">See what was resolved</a>
		{/snippet}
	</EmptyState>
{:else}
	<div class="layout">
		<nav class="index" aria-label="Review sections">
			<ul>
				{#each sections as sec (sec.id)}
					<li class:sub={sec.sub}>
						<a href="#{sec.id}" onclick={(e) => jump(e, sec.id)}>
							<span class="label">{sec.label}</span>
							<span class="n">{sec.count}</span>
						</a>
					</li>
				{/each}
			</ul>
		</nav>
		<div class="queues">
			{#if review.groupings.length > 0}
				<ReviewSection {review} queue="groupings" what="more groupings">
					<p class="muted">
						Folders the scanner could not confirm on its own. Nothing on disk is moved or deleted
						whichever way you answer — <strong>Not one book</strong> records that you said so and stops
						the queue asking, leaving the audio where it is so you can re-file the folder and scan again.
					</p>

					{#each byReason as group (group.headline)}
						{@render reasonHead(anchor(group.headline), group.headline, group.items.length)}

						{#each group.items as g, index (g.id)}
							{@const d = doubt(g.signals)}
							<BookRow
								as="article"
								cover={bookCover(g.edition_id)}
								title={g.title}
								beat={beat(index)}
							>
								{#snippet facts()}
									<span>
										{mediumLabel(g.format)}
										{#if d.fileCount}· {d.fileCount} files{/if}
										{#if confidence(g.confidence)}· {confidence(g.confidence)}{/if}
									</span>
									{#if d.location}
										<!-- The question's real answer is usually a filing job,
										     and nobody can do one without being told which
										     folder. -->
										<span class="where">{d.location}</span>
									{/if}
								{/snippet}

								<!-- THE reason, in the engine's own measured words. One
						     sentence, at the top, where the reader looks first —
						     rather than the sixth clause of a concatenated dump. -->
								{#if d.observation}
									<p class="fs-finding">{d.observation}</p>
								{:else}
									<p class="fs-finding">
										Nothing disagreed — there was just not enough evidence to be sure on its own.
									</p>
								{/if}

								{#if corroboration(d)}
									<p class="muted agree">{corroboration(d)}</p>
								{/if}

								<div class="fs-actions">
									<button
										class="fs-btn fs-btn--ghost fs-btn--compact"
										aria-expanded={openChecks[g.id] === true}
										onclick={() => (openChecks[g.id] = !openChecks[g.id])}
									>
										{openChecks[g.id] ? 'Hide checks' : 'All checks'}
									</button>
									<button
										class="fs-btn fs-btn--ghost fs-btn--compact"
										aria-expanded={openFiles[g.id] === true}
										onclick={() => toggleFiles(g.id)}
									>
										{openFiles[g.id] ? 'Hide files' : 'Show files'}
									</button>
									<span class="spacer"></span>
									<!-- The answer this card was missing. A yes/no question with
							     only a yes button is not answerable, and for a folder
							     holding several books "no" is the true answer. -->
									<button
										class="fs-btn fs-btn--ghost fs-btn--compact"
										disabled={review.busy[g.id]}
										onclick={() => review.resolveGrouping(g.id, GROUPING_ANSWERS.no)}
									>
										Not one book
									</button>
									<button
										class="fs-btn fs-btn--compact"
										disabled={review.busy[g.id]}
										onclick={() => review.resolveGrouping(g.id, GROUPING_ANSWERS.yes)}
									>
										Yes, one book
									</button>
								</div>

								{#if openChecks[g.id]}
									<!-- A table, not a paragraph. Six checks with a verdict each
							     is tabular data, and rendering it as prose is what made
							     the one that mattered impossible to find. -->
									<table class="checks">
										<thead>
											<tr><th>Check</th><th>Verdict</th><th>What it saw</th></tr>
										</thead>
										<tbody>
											{#each d.all as sig (sig.name)}
												<tr class:dissent={sig.verdict === 'dissent'}>
													<th scope="row">{signalLabel(sig.name)}</th>
													<td>{verdictLabel(sig.verdict)}</td>
													<td>{sig.observation || '—'}</td>
												</tr>
											{/each}
										</tbody>
									</table>
								{/if}

								{#if openFiles[g.id]}
									{#if review.files[g.id]}
										<!-- A FOLDER SAID ONCE, under its library: a card of
										     thirty-two files that each began with the same
										     /media/audiobooks/Author-Title/ was thirty-two
										     copies of the part that does not differ. -->
										<ScrollRegion label="The files of {g.title}">
											<ul class="files">
												{#each byFolder(review.files[g.id], (f) => f.path) as folder (folder.dir)}
													<li class="folder">
														<PathText path={folder.dir} root={folder.items[0].item.root} />
													</li>
													{#each folder.items as { item: f, name } (f.id)}
														<li class="file">
															<code class="fs-code-inline" title={f.path}>{name}</code>
															<span class="muted">
																{[
																	f.size_bytes ? fileSize(f.size_bytes) : '',
																	f.duration_seconds ? runtime(Math.round(f.duration_seconds)) : '',
																	f.codec ?? '',
																	f.role !== 'content' ? f.role : ''
																]
																	.filter(Boolean)
																	.join(' · ')}
															</span>
															{#if f.stated}
																<!-- What the file says it IS: the evidence the
												     names alone could not give — "South Sea Tales"
												     beside "A Dog of Flanders" answers the card. -->
																<span class="stated">
																	Says it is <strong>{f.stated.title || 'untitled'}</strong
																	>{#if f.stated.authors?.length}&nbsp;by {f.stated.authors.join(
																			' and '
																		)}{/if}{#if f.stated.isbn}&nbsp;· ISBN {f.stated
																			.isbn}{/if}{#if f.stated.language}&nbsp;·
																		{f.stated.language}{/if}
																</span>
															{/if}
														</li>
													{/each}
												{/each}
											</ul>
										</ScrollRegion>
										{#if totalRuntime(g.id)}
											<!-- The decisive number for an audiobook: twelve files
									     summing to 11h58m against a stated 12h01m answers
									     the question by itself. -->
											<p class="muted total">
												{review.files[g.id].length} files · {totalRuntime(g.id)} in total
											</p>
										{/if}
									{:else}
										<p class="muted">Loading files…</p>
									{/if}
								{/if}
							</BookRow>
						{/each}
					{/each}
				</ReviewSection>
			{/if}

			{#if review.pairs.length > 0}
				<ReviewSection {review} queue="pairs" what="more pairs">
					<p class="muted">
						Two groupings that look related. Answering merges, joins or separates them.
					</p>

					{#each review.pairs as p, index (p.id)}
						{@const chosen = pick(p)}
						<article class="fs-stack fs-card fs-deal" style="--beat: {beat(index)}">
							<div class="head">
								<div class="what">
									<!-- The library beside each title, because a scan only takes back a
							     stale card for groupings it saw itself — so this names
							     the scan that would clear the card. It is also the only thing
							     separating the two sides of a cross-format pair, where both
							     titles are the same book under two formats. -->
									<!-- Each side with its own cover: two covers side by side
							     answer "same book?" faster than two titles do. -->
									<div class="side">
										<Cover src={bookCover(p.left.edition_id)} />
										<span class="fs-name">{p.left.title}</span>
										<span class="muted">in {p.left.library_name}</span>
									</div>
									<span class="muted">and</span>
									<div class="side">
										<Cover src={bookCover(p.right.edition_id)} />
										<span class="fs-name">{p.right.title}</span>
										<span class="muted">in {p.right.library_name}</span>
									</div>
									<span class="muted">
										Proposed: {relationLabel(p.proposed)}
										{#if confidence(p.confidence)}· {confidence(p.confidence)}{/if}
									</span>
								</div>
							</div>

							{@render evidence(evidenceRows(p.evidence))}

							<div class="fs-stack fs-stack--2">
								{#each RELATIONS as r (r.value)}
									<label class="answer" class:on={chosen.resolution === r.value}>
										<input
											type="radio"
											name={`rel-${p.id}`}
											value={r.value}
											checked={chosen.resolution === r.value}
											onchange={() => setResolution(p, r.value)}
										/>
										<span>
											<strong>{r.label}</strong>
											<span class="muted">{r.blurb}</span>
										</span>
									</label>
								{/each}
							</div>

							<!-- Which side survives is only meaningful when one is being
					     absorbed. For `distinct` nothing is removed, so asking would
					     be a question with no consequence. -->
							{#if chosen.resolution !== 'distinct'}
								<div class="fs-field keep">
									<label for={`keep-${p.id}`}>Keep</label>
									<select
										id={`keep-${p.id}`}
										class="fs-input"
										value={chosen.keep}
										onchange={(e) => setKeep(p, e.currentTarget.value)}
									>
										<!-- The library disambiguates: a cross-format pair carries the
								     same title on both sides, so two bare titles would offer the
								     same-looking choice twice. -->
										<option value={p.left.grouping_id}>
											{p.left.title} — {p.left.library_name}
										</option>
										<option value={p.right.grouping_id}>
											{p.right.title} — {p.right.library_name}
										</option>
									</select>
									<span class="muted">
										{chosen.resolution === 'part_of'
											? 'Pick the half that comes FIRST — the other is appended after it.'
											: 'The other edition is removed. No files on disk are deleted.'}
									</span>
								</div>
							{/if}

							<div class="fs-actions">
								<button
									class="fs-btn fs-btn--compact"
									disabled={review.busy[p.id]}
									onclick={() => review.resolvePair(p.id, chosen.resolution, chosen.keep)}
								>
									{review.busy[p.id] ? 'Applying…' : 'Apply'}
								</button>
							</div>
						</article>
					{/each}
				</ReviewSection>
			{/if}

			{#if review.flags.length > 0}
				<ReviewSection {review} queue="flags" what="more flags">
					<p class="muted">Books somebody flagged without saying what the right answer is.</p>

					{#each review.flags as f, index (f.id)}
						<BookRow
							as="article"
							cover={bookCover(f.entity_id)}
							title={f.book_title || 'A book with no title on record'}
							beat={beat(index)}
						>
							{#snippet facts()}
								{f.field_name ? `${f.field_name} is wrong` : 'Something here is wrong'}
								{#if f.raised_by}· marked by {f.raised_by}{/if}
							{/snippet}

							{#if f.note}
								<p class="note fs-aside">{f.note}</p>
							{/if}

							<div class="fs-actions">
								<a class="fs-btn fs-btn--compact fs-btn--ghost" href={bookHref(f.entity_id)}>
									Open the book
								</a>
								<button
									class="fs-btn fs-btn--compact"
									disabled={review.busy[f.id]}
									onclick={() => review.clearFlag(f.id, f.entity_id, f.field_name ?? '')}
								>
									{review.busy[f.id] ? 'Clearing…' : 'Clear the flag'}
								</button>
							</div>
						</BookRow>
					{/each}
				</ReviewSection>
			{/if}

			{#if review.alerts.length > 0}
				<ReviewSection {review} queue="alerts" what="more alerts">
					<p class="muted">Raised while cataloguing. Dismissing one records what you decided.</p>
					{#if reread}
						<p class="muted" role="status">{reread}</p>
					{/if}

					{#each alertsByKind as group (group.headline)}
						{@render reasonHead(
							anchor('look ' + group.headline),
							group.headline,
							group.items.length
						)}
						{#each group.items as a, index (a.id)}
							<!-- The finding is the heading above, and the card is the
						     book. It used to lead with the schema's field name over
						     "misfiled_format · warning · edition", which states the
						     problem in none of the reader's words and never says which
						     book it is about; then with the finding repeated on every
						     card, which is what the heading replaces. -->
							<BookRow
								as="article"
								cover={entityCover(a.entity_kind, a.entity_id) || undefined}
								title={a.book_title || alertHeadline(a.kind)}
								beat={beat(index)}
							>
								{#snippet actions()}
									<button
										class="fs-btn fs-btn--ghost fs-btn--compact"
										disabled={review.busy[a.id]}
										onclick={() => review.dismissAlert(a.id)}
									>
										Dismiss
									</button>
								{/snippet}
								{#if alertMessage(a.detail)}
									<p class="fs-finding">{alertMessage(a.detail)}</p>
								{/if}
								<!-- The file names another book by the same author:
							     the answer is the book page's "This is a different book",
							     offered here so the card can be settled where it is read.
							     A card, not an automatic re-read — about half of these
							     have the record right (Sherlock Holmes Book 18
							     is The Land of Mist), and Dismiss is that answer. -->
								<!-- A copy far shorter than its book: the answer is which
							     part it is, taken here, and Dismiss says it is the whole
							     book. -->
								{#if a.kind === 'catalogue_short' && a.entity_kind === 'edition'}
									<PartAnswer
										busy={review.busy[a.id]}
										onanswer={(part) => review.answerPart(a.id, a.entity_id, part)}
									/>
								{/if}
								{#if a.kind === 'catalogue_mismatch' && a.entity_kind === 'edition' && a.book_title}
									<div class="fs-stack fs-stack--2">
										<ReadAgain
											book={{
												id: a.entity_id,
												title: a.book_title,
												format: a.book_format ?? 'copy'
											}}
											onreread={(said) => {
												reread = `${a.book_title}: ${said}`;
												review.settled(a.id);
											}}
										/>
									</div>
								{/if}
								{@render evidence(alertEvidence(a.detail))}
							</BookRow>
						{/each}
					{/each}
				</ReviewSection>
			{/if}
		</div>
	</div>
{/if}

<style>
	.resolved-link {
		margin: 0 0 var(--fs-space-4);
		font-size: var(--fs-size-body-sm);
	}
	/* Sticks just under the app header, whose height that header publishes.
	   Opaque and raised because it scrolls over cards, and at a z-index below
	   the header so it slides under rather than over the nav. */
	.banner {
		position: sticky;
		top: var(--fl-header-height, 0px);
		z-index: 5;
		margin: 0 0 var(--fs-space-5);
		padding: var(--fs-space-3) var(--fs-space-4);
		border: var(--fs-border);
		border-radius: var(--fs-radius-md);
		background: var(--fs-surface-raised);
	}
	/* The index beside the queue, a rail on a wide screen and a strip that
	   scrolls sideways on a narrow one. Sticky either way, so nobody has to
	   scroll back up for it. */
	.layout {
		display: grid;
		grid-template-columns: 14rem minmax(0, 1fr);
		gap: var(--fs-space-6);
		align-items: start;
	}
	.index {
		position: sticky;
		top: calc(var(--fl-header-height, 0px) + var(--fs-space-4));
	}
	.index ul {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
	}
	.index a {
		display: flex;
		justify-content: space-between;
		align-items: baseline;
		gap: var(--fs-space-2);
		padding: var(--fs-space-1) var(--fs-space-2);
		border-radius: var(--fs-radius-sm);
		color: var(--fs-text-primary);
		text-decoration: none;
		font-size: var(--fs-size-body-sm);
	}
	.index a:hover {
		background: var(--fs-surface-hover);
	}
	.index .sub a {
		padding-left: var(--fs-space-4);
		color: var(--fs-text-secondary);
	}
	.n {
		color: var(--fs-text-secondary);
		font-variant-numeric: tabular-nums;
	}
	.queues .reason {
		scroll-margin-top: calc(
			var(--fl-header-height, 0px) + var(--rq-index, 0px) + var(--fs-space-3)
		);
	}
	@media (max-width: 56rem) {
		.layout {
			grid-template-columns: minmax(0, 1fr);
			gap: var(--fs-space-4);
			--rq-index: 2.75rem;
		}
		.index {
			top: var(--fl-header-height, 0px);
			z-index: 4;
			height: var(--rq-index);
			overflow-x: auto;
			background: var(--fs-surface-page);
			border-bottom: var(--fs-border);
		}
		.index ul {
			flex-direction: row;
			align-items: center;
			height: 100%;
			white-space: nowrap;
		}
		.index .sub a {
			padding-left: var(--fs-space-2);
		}
	}

	/* The finding, above the books that share it. Sticky so it stays legible
	   while scrolling a run of forty cards that all say the same thing —
	   without it the reader loses track of which question they are answering. */
	.reason {
		position: sticky;
		/* Under the app header, and under the index strip where there is one:
		   at top 0 it slid beneath the header and out of sight. */
		top: calc(var(--fl-header-height, 0px) + var(--rq-index, 0px));
		z-index: 1;
		display: flex;
		align-items: baseline;
		gap: var(--fs-space-2);
		margin: var(--fs-space-5) 0 0;
		padding: var(--fs-space-2) 0;
		background: var(--fs-surface-page);
		font-family: var(--fs-font-display);
		font-size: var(--fs-size-h3);
		font-weight: var(--fs-weight-medium);
	}
	.reason:first-of-type {
		margin-top: var(--fs-space-2);
	}

	.agree {
		margin: 0;
		font-size: var(--fs-size-body-sm);
	}
	.where {
		flex-basis: 100%;
		font-size: var(--fs-size-body-sm);
		/* A path is the one string here that must not be re-wrapped into
		   something that looks like prose. */
		word-break: break-word;
	}
	/* Pushes the two answers to the right, away from the two disclosures — so
	   "Not one book" cannot be pressed while reaching for "Show files". */
	.spacer {
		flex: 1;
	}

	.checks {
		width: 100%;
		border-collapse: collapse;
		font-size: var(--fs-size-body-sm);
	}
	.checks th,
	.checks td {
		text-align: left;
		vertical-align: top;
		padding: var(--fs-space-2) var(--fs-space-3) var(--fs-space-2) 0;
		border-bottom: var(--fs-border);
		font-weight: var(--fs-weight-regular, 400);
	}
	.checks thead th {
		color: var(--fs-text-secondary);
	}
	.checks tbody th {
		white-space: nowrap;
	}
	.checks .dissent td,
	.checks .dissent th {
		color: var(--fs-accent);
	}
	.head {
		display: flex;
		justify-content: space-between;
		align-items: flex-start;
		gap: var(--fs-space-4);
		flex-wrap: wrap;
	}
	.what {
		flex: 1;
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
		min-width: 0;
	}
	/* Title and library on one line, wrapping to two on a narrow screen rather
	   than squeezing the title. */
	.side {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--fs-space-2);
		min-width: 0;
	}
	.evidence {
		display: grid;
		grid-template-columns: minmax(8rem, max-content) 1fr;
		gap: var(--fs-space-1) var(--fs-space-4);
		margin: 0;
		font-size: var(--fs-size-body-sm);
	}
	.evidence dt {
		color: var(--fs-text-secondary);
	}
	.evidence dd {
		margin: 0;
	}
	.files {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
		font-size: var(--fs-size-body-sm);
	}
	.files .file {
		padding-left: var(--fs-space-3);
	}
	.files li {
		display: flex;
		gap: var(--fs-space-2);
		align-items: baseline;
		flex-wrap: wrap;
	}
	.stated {
		flex-basis: 100%;
		color: var(--fs-text-secondary);
	}
	.total {
		margin: 0;
		font-size: var(--fs-size-body-sm);
	}
	.answer {
		display: flex;
		gap: var(--fs-space-3);
		align-items: flex-start;
		padding: var(--fs-space-3);
		border: var(--fs-border);
		border-radius: var(--fs-radius-md, 8px);
		cursor: pointer;
	}
	.answer span {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
		font-size: var(--fs-size-body-sm);
	}
	/* The accent marks the chosen answer and nothing else here — identity, not
	   action, the same rule the nav and the settings tabs follow. */
	.answer.on {
		border-color: var(--fs-accent);
	}
	.keep {
		max-width: var(--fs-layout-form);
	}
</style>

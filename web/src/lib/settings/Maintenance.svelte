<script lang="ts">
	import { api, fieldsOf, messageFor } from '#lib/api.ts';
	import ConfirmInline from '#lib/ConfirmInline.svelte';
	import Sidecars from './Sidecars.svelte';
	import Integrity from './Integrity.svelte';
	import Scans from './Scans.svelte';
	import SettingsBlock from './SettingsBlock.svelte';
	import Tidy from './Tidy.svelte';
	import { TIDY_GROUPS } from './groups';
	import { plural } from '#lib/format.ts';

	// The word the server also checks. Duplicated deliberately: the client copy
	// is what the label tells the operator to type, and the server copy is what
	// actually gates the endpoint. Neither trusts the other.
	const CONFIRM_WORD = 'erase';

	type Reset = {
		removed: { works: number; editions: number; media_files: number; alerts: number };
		started: { id: string }[];
	};

	// Two steps AND a typed word, where a library removal is two steps alone.
	// The difference is what an accident costs: removing a library forgets a
	// configuration you can retype in a minute, and this discards every
	// grouping decision and every reading position in the database.
	let armed = $state(false);
	let typed = $state('');
	let busy = $state(false);
	let error = $state('');
	let fieldError = $state('');
	let done = $state<Reset | null>(null);

	const ready = $derived(typed.trim().toLowerCase() === CONFIRM_WORD);

	// Clearing the previous result on the way in, so a second pass never shows
	// last time's numbers above this time's confirmation.
	function arm() {
		armed = true;
		done = null;
	}

	function cancel() {
		armed = false;
		typed = '';
		fieldError = '';
		error = '';
	}

	async function erase() {
		if (!ready || busy) return;
		busy = true;
		error = '';
		fieldError = '';
		try {
			done = await api.post<Reset>('/api/maintenance/reset-catalogue', { confirm: typed.trim() });
			armed = false;
			typed = '';
		} catch (err) {
			// A 422 is the server's own check on the same word, and belongs
			// beside the field rather than above the card.
			const confirm = fieldsOf(err)?.confirm;
			if (confirm) fieldError = confirm;
			else error = messageFor(err, 'Could not erase the catalogue.');
		} finally {
			busy = false;
		}
	}

	function count(n: number, one: string, many: string) {
		return `${n.toLocaleString()} ${plural(n, one, many)}`;
	}
</script>

<section class="fs-stack fs-stack--4">
	<h2>Maintenance</h2>
	<p class="muted">
		How the shelf is kept: whether the catalogue agrees with the disk, the sidecars beside each
		book, and when each library was last read.
	</p>

	<!-- The checks say whether the erase below is needed, so they come before
	     the button that does it. -->
	<Integrity />

	<div class="block">
		<Sidecars />
	</div>

	<section class="fs-stack block" aria-labelledby="maintenance-scans">
		<h3 id="maintenance-scans">Scans</h3>
		<Scans />
	</section>

	<!-- The daily tidy: how long each kind of history is kept, and
	     what the last pass removed. Headed by the group's own title. -->
	<section class="fs-stack block" aria-labelledby="group-tidy">
		<SettingsBlock groups={TIDY_GROUPS} label="the tidy settings" />
		<Tidy />
	</section>

	{#if error}
		<p class="fs-form-error" role="alert">{error}</p>
	{/if}

	{#if done}
		<!-- The outcome, in the numbers the operator can check against what they
		     were looking at a moment ago. "Done" on its own is indistinguishable
		     from a button that did nothing. -->
		<div class="fs-stack fs-stack--2 fs-card result" role="status">
			<p class="fs-name">The catalogue was erased.</p>
			<p class="muted">
				Removed {count(done.removed.editions, 'book', 'books')}, {count(
					done.removed.works,
					'work',
					'works'
				)}, {count(done.removed.media_files, 'file', 'files')} and {count(
					done.removed.alerts,
					'alert',
					'alerts'
				)}.
			</p>
			<p class="muted">
				{#if done.started.length}
					Scanning has started again — {count(done.started.length, 'folder', 'folders')} underway. Watch
					it on the Libraries tab.
				{:else}
					Scanning will start again on its own within a minute. Watch it on the Libraries tab.
				{/if}
			</p>
		</div>
	{/if}

	<div class="fs-card danger">
		<h3>Erase the catalogue and scan again</h3>
		<p>
			Throws away everything the scanner worked out and reads the folders from scratch. This is the
			fix for a catalogue that came out wrong — duplicated books, bad groupings — and it is the
			wrong tool for anything else.
		</p>

		<div class="two">
			<div>
				<p class="fs-name">What goes</p>
				<ul class="muted">
					<li>Every book, work, edition and chapter</li>
					<li>Authors, narrators and series</li>
					<li>Grouping decisions, including review questions already answered</li>
					<li>Metadata alerts and scan history</li>
					<li>Reading positions, bookmarks, highlights and finished marks</li>
				</ul>
			</div>
			<div>
				<p class="fs-name">What stays</p>
				<ul class="muted">
					<li>Your files — nothing on disk is moved, changed or deleted</li>
					<li>Accounts, invites and who can see which library</li>
					<li>Libraries, folders and every setting</li>
					<li>Metadata: the providers, their keys and their cached lookups</li>
				</ul>
			</div>
		</div>

		{#if !armed}
			<div class="fs-actions">
				<button class="fs-btn fs-btn--destructive" onclick={arm}> Erase the catalogue… </button>
			</div>
		{:else}
			<div class="confirm">
				<ConfirmInline
					confirm="Erase and rescan"
					busyLabel="Erasing…"
					cancel="Cancel"
					compact={false}
					{busy}
					{ready}
					onconfirm={erase}
					oncancel={cancel}
				>
					Everything under <strong>What goes</strong> is erased, and every library is scanned again.
					Your files stay as they are.
					{#snippet fields()}
						<div class="fs-field">
							<label for="reset-confirm">
								Type <strong>{CONFIRM_WORD}</strong> to confirm
							</label>
							<input
								id="reset-confirm"
								class="fs-input"
								type="text"
								autocomplete="off"
								bind:value={typed}
								disabled={busy}
								aria-invalid={fieldError ? 'true' : undefined}
							/>
							{#if fieldError}
								<p class="fs-field-error">{fieldError}</p>
							{/if}
						</div>
					{/snippet}
				</ConfirmInline>
			</div>
		{/if}
	</div>
</section>

<style>
	.block h3 {
		margin: 0;
	}
	/* The only place in the app that borrows the error colour for a resting
	   state. It is not reporting a failure — it is saying that the card is a
	   different kind of thing from the settings on every other tab. */
	.danger {
		border-left: var(--fs-border-mark-width) solid var(--fs-error);
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-4);
	}
	.danger p {
		margin: 0;
		font-size: var(--fs-size-body-sm);
		line-height: var(--fs-leading-body);
	}
	.two {
		display: grid;
		gap: var(--fs-space-4);
		grid-template-columns: repeat(auto-fit, minmax(16rem, 1fr));
	}
	.two ul {
		margin: var(--fs-space-2) 0 0;
		padding-left: var(--fs-space-4);
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
	}
	.confirm {
		max-width: var(--fs-layout-form);
	}
	.result p {
		margin: 0;
	}
</style>

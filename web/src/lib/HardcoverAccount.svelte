<script lang="ts">
	import { onDestroy, onMount } from 'svelte';
	import Fold from '#lib/Fold.svelte';
	import { count, when } from '#lib/format.ts';
	import { api, ApiError, fieldsOf, messageFor } from '#lib/api.ts';
	import HardcoverGoal from '#lib/HardcoverGoal.svelte';
	import HardcoverLedger from '#lib/HardcoverLedger.svelte';

	// This person's own Hardcover account. The token is theirs: it is
	// sent once, when they link, and never comes back — the server answers
	// with who Hardcover says it belongs to and whether it still works.
	type Account = {
		linked: boolean;
		has_token: boolean;
		method?: string;
		hardcover_user_id?: number;
		username?: string;
		profile_url?: string;
		state?: 'ok' | 'relink';
		problem?: string;
		linked_at?: string;
		/** Whether their reading is sent to Hardcover. */
		send_status?: boolean;
		/** Their Hardcover shelves read back. */
		pull_shelves?: boolean;
		pulled_at?: string;
		pull_result?: string;
		pulled_books?: number;
		/** "Read now" was pressed and has not run yet. */
		pull_asked?: boolean;
		checked_at?: string;
		/** This server can sign readers in with a code. */
		oauth_available?: boolean;
		/** A sign-in under way, when the page was left mid-way. */
		pending?: Pending;
		/** The extra scopes their sign-in lacks: write:reviews, read:goals. */
		missing_extras?: string[];
	};

	/** A sign-in under way: the code to enter at Hardcover, and where. */
	type Pending = {
		user_code: string;
		verification_uri: string;
		verification_uri_complete?: string;
		expires_at: string;
		interval_seconds: number;
	};
	type Poll = {
		state: 'pending' | 'linked' | 'denied' | 'expired';
		account?: Account;
		pending?: Pending;
	};

	let account = $state<Account | null>(null);
	let loadError = $state('');
	let token = $state('');
	let busy = $state(false);
	let error = $state('');
	let note = $state('');

	onMount(async () => {
		try {
			account = await api.get<Account>('/api/account/hardcover');
			// Left mid-sign-in: carry on waiting for it.
			if (account.pending) {
				pending = account.pending;
				schedule(pending.interval_seconds);
			}
		} catch (err) {
			loadError = messageFor(err, 'Could not read your Hardcover link.');
		}
	});

	// ---------- signing in with a code ----------
	//
	// The server asks Hardcover for a code; the reader enters it at
	// hardcover.app/link; this page asks the server every few seconds whether
	// they have. The server never asks Hardcover faster than Hardcover allows,
	// whatever this page does.
	let pending = $state<Pending | null>(null);
	let timer: ReturnType<typeof setTimeout> | null = null;
	let gone = false;

	function schedule(seconds: number) {
		if (gone) return;
		if (timer) clearTimeout(timer);
		timer = setTimeout(() => void poll(), Math.max(1, seconds) * 1000);
	}

	onDestroy(() => {
		gone = true;
		if (timer) clearTimeout(timer);
	});

	async function connect() {
		busy = true;
		error = '';
		note = '';
		try {
			pending = await api.post<Pending>('/api/account/hardcover/device');
			schedule(pending.interval_seconds);
		} catch (err) {
			error = messageFor(err, 'Could not start signing in to Hardcover.');
		} finally {
			busy = false;
		}
	}

	async function poll() {
		let next = pending?.interval_seconds ?? 5;
		try {
			const res = await api.post<Poll>('/api/account/hardcover/device/poll');
			if (res.state === 'pending') {
				if (res.pending) pending = res.pending;
				next = pending?.interval_seconds ?? next;
			} else if (res.state === 'linked' && res.account) {
				pending = null;
				account = res.account;
				note = 'Connected to Hardcover.';
			} else {
				pending = null;
				error =
					res.state === 'denied'
						? 'The sign-in was declined on Hardcover.'
						: 'The code ran out before it was entered. Start again.';
			}
		} catch (err) {
			if (err instanceof ApiError && err.status === 404) {
				pending = null;
			} else {
				// A missed ask is not the end of the sign-in; the next one retries.
				error = messageFor(err, 'Could not reach Hardcover. Still trying.');
			}
		} finally {
			// Re-armed here, whatever the ask did, for as long as a
			// sign-in is under way.
			if (pending) schedule(next);
		}
	}

	async function cancelSignIn() {
		pending = null;
		if (timer) clearTimeout(timer);
		try {
			await api.del('/api/account/hardcover/device');
		} catch {
			/* It runs out by itself on Hardcover's side. */
		}
	}

	async function act(what: () => Promise<Account | undefined>, done: string, fallback: string) {
		busy = true;
		error = '';
		note = '';
		try {
			const res = await what();
			account = res ?? { linked: false, has_token: false };
			note = done;
		} catch (err) {
			error = fieldsOf(err)?.token || messageFor(err, fallback);
		} finally {
			busy = false;
		}
	}

	function link() {
		if (!token.trim()) {
			error = 'Paste your Hardcover API token.';
			return;
		}
		void act(
			async () => {
				const res = await api.put<Account>('/api/account/hardcover', { token });
				// Gone from the page the moment it is stored.
				token = '';
				return res;
			},
			'Linked.',
			'Could not link your Hardcover account.'
		);
	}

	const check = () =>
		act(
			() => api.post<Account>('/api/account/hardcover/check'),
			'Checked.',
			'Could not check your Hardcover link.'
		);

	const unlink = () =>
		act(
			async () => {
				await api.del('/api/account/hardcover');
				return undefined;
			},
			'Unlinked. Your token is forgotten here; you can also revoke it on Hardcover.',
			'Could not unlink your Hardcover account.'
		);

	// The reader's own switch for sending their reading. Off drops anything
	// not yet sent.
	const setSending = (on: boolean) =>
		act(
			() => api.put<Account>('/api/account/hardcover/sync', { send_status: on }),
			on ? 'Your reading will be sent to Hardcover.' : 'Nothing more will be sent to Hardcover.',
			'Could not save that.'
		);

	// Reading their shelves back. Off forgets the copy of their shelves.
	const setPulling = (on: boolean) =>
		act(
			() => api.put<Account>('/api/account/hardcover/sync', { pull_shelves: on }),
			on
				? 'Your Hardcover shelves will be read shortly.'
				: 'Your Hardcover shelves are no longer read, and what was read is forgotten.',
			'Could not save that.'
		);

	const readNow = () =>
		act(
			() => api.post<Account>('/api/account/hardcover/pull'),
			'Your Hardcover shelves will be read in a moment.',
			'Could not ask for that.'
		);

	function pulledLine(a: Account): string {
		if (a.pull_asked) return 'Reading your shelves…';
		if (!a.pulled_at) return 'Not read yet.';
		const on = when(a.pulled_at);
		const n = a.pulled_books ?? 0;
		return `Read ${count(n, 'book')} from your Hardcover${on ? ` on ${on}` : ''}.`;
	}

	const needsToken = $derived(!account?.linked || account.state === 'relink');
</script>

<section class="fs-stack fs-card" aria-labelledby="hc-account">
	<h2 id="hc-account" class="fs-name">Hardcover</h2>
	<p class="muted">
		Link your own Hardcover account so what you read here can reach your Hardcover library. It is
		yours alone — nobody else on this server can see or use it.
	</p>

	{#if loadError}
		<p class="fs-form-error" role="alert">{loadError}</p>
	{:else if account}
		{#if account.linked}
			<p class="who">
				Linked as
				{#if account.profile_url}
					<a href={account.profile_url} target="_blank" rel="noopener noreferrer"
						>@{account.username}</a
					>
				{:else}
					Hardcover user {account.hardcover_user_id}
				{/if}
			</p>
			<label class="fs-check">
				<input
					type="checkbox"
					checked={account.send_status ?? false}
					disabled={busy}
					onchange={(e) => setSending(e.currentTarget.checked)}
				/>
				Send what I start, finish and give up on to my Hardcover
			</label>
			<label class="fs-check">
				<input
					type="checkbox"
					checked={account.pull_shelves ?? false}
					disabled={busy}
					onchange={(e) => setPulling(e.currentTarget.checked)}
				/>
				Read my Hardcover shelves, so books here show where they stand there
			</label>
			{#if account.pull_shelves}
				<div class="pulled">
					<p class="muted">
						{pulledLine(account)}
						{#if account.pull_result}{account.pull_result}{/if}
					</p>
					<div class="fs-actions">
						<button
							class="fs-btn fs-btn--ghost fs-btn--compact"
							disabled={busy || account.pull_asked}
							onclick={readNow}>Read now</button
						>
					</div>
				</div>
			{/if}
			{#if account.state === 'relink'}
				<p class="fs-form-error" role="alert">{account.problem}</p>
			{:else if account.missing_extras?.length && account.oauth_available && !pending}
				<!-- Asked for since they signed in, and only a new sign-in can
				     grant them (Hardcover's rule). Nothing else waits on it. -->
				<p class="muted">
					Connect again to let Fabled Librarian send your reviews and show your reading goal.
				</p>
				<div class="fs-actions">
					<button class="fs-btn fs-btn--ghost fs-btn--compact" disabled={busy} onclick={connect}
						>Connect again</button
					>
				</div>
			{/if}
			{#if account.state !== 'relink'}
				<HardcoverGoal />
			{/if}
		{/if}

		{#if pending}
			<div class="fs-stack fs-stack--2" aria-live="polite">
				<p>
					Go to
					<a
						href={pending.verification_uri_complete || pending.verification_uri}
						target="_blank"
						rel="noopener noreferrer">{pending.verification_uri.replace(/^https?:\/\//, '')}</a
					>
					and enter this code:
				</p>
				<p class="code" aria-label="Your code">{pending.user_code}</p>
				<p class="muted">Waiting for you to approve it on Hardcover…</p>
				<div class="fs-actions">
					<button class="fs-btn fs-btn--ghost" onclick={cancelSignIn}>Cancel</button>
				</div>
			</div>
		{:else if needsToken && account.oauth_available}
			<div class="fs-actions">
				<button class="fs-btn" disabled={busy} onclick={connect}>
					{busy ? 'Starting…' : account.linked ? 'Connect again' : 'Connect with Hardcover'}
				</button>
			</div>
		{/if}

		{#if needsToken && !pending}
			{#if account.oauth_available}
				<Fold label="Use a personal token instead">
					{@render paste()}
				</Fold>
			{:else}
				{@render paste()}
			{/if}
		{/if}

		{#snippet paste()}
			<form
				class="paste"
				onsubmit={(e) => {
					e.preventDefault();
					link();
				}}
			>
				<label class="fs-name" for="hc-token">Your Hardcover API token</label>
				<p class="muted">
					Copy it from <a
						href="https://hardcover.app/account/api"
						target="_blank"
						rel="noopener noreferrer">hardcover.app/account/api</a
					>. It is checked with Hardcover before it is kept, and never shown again.
				</p>
				<div class="row">
					<input
						id="hc-token"
						class="fs-input"
						type="password"
						autocomplete="off"
						spellcheck="false"
						bind:value={token}
					/>
					<button class="fs-btn" disabled={busy}>
						{busy ? 'Checking…' : account?.linked ? 'Link again' : 'Link'}
					</button>
				</div>
			</form>
		{/snippet}

		{#if error}
			<p class="fs-form-error" role="alert">{error}</p>
		{:else if note}
			<p class="muted" role="status">{note}</p>
		{/if}

		{#if account.linked}
			<div class="fs-actions">
				<button class="fs-btn fs-btn--ghost" disabled={busy} onclick={check}>Check again</button>
				<button class="fs-btn fs-btn--ghost" disabled={busy} onclick={unlink}>Unlink</button>
			</div>
		{/if}
	{/if}
</section>

{#if account?.linked}
	<!-- What was sent, and a retry for what failed. -->
	<HardcoverLedger />
{/if}

<style>
	h2,
	p {
		margin: 0;
	}
	.paste {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-2);
		min-width: 0;
	}
	.row {
		display: flex;
		flex-wrap: wrap;
		gap: var(--fs-space-2);
	}
	.code {
		font-family: var(--fs-font-mono);
		font-size: var(--fs-size-h2);
		letter-spacing: 0.15em;
	}
	.pulled {
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
		padding-left: var(--fs-space-4);
	}
	.row .fs-input {
		flex: 1 1 16rem;
		min-width: 0;
	}
</style>

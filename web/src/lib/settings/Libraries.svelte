<script lang="ts">
	import FieldNote from '#lib/FieldNote.svelte';
	import GhostRows from '#lib/GhostRows.svelte';
	import PathText from '#lib/PathText.svelte';
	import EmptyState from '#lib/EmptyState.svelte';
	import StatusChip from '#lib/StatusChip.svelte';
	import ConfirmInline from '#lib/ConfirmInline.svelte';
	import { beat } from '#lib/stagger.ts';
	import { api, fieldsOf, messageFor, type Page, type Member } from '#lib/api.ts';
	import Dialog from '#lib/Dialog.svelte';
	import { Resource } from '#lib/resource.svelte.ts';
	import LibraryGrant from './LibraryGrant.svelte';
	import { setLibraryAccess } from './access';
	import type { Library, RootFolder } from './types';
	import { ScanTracker, summarise } from './scans.svelte';
	import { ago, mediumLabel } from '#lib/format.ts';

	type Access = { user_id: string; username: string; display_name: string; can_manage: boolean };

	const libraries = new Resource<Library>(
		() => api.get<Page<Library>>('/api/libraries'),
		'Could not load your libraries.'
	);
	const users = new Resource<Member>(
		() => api.get<Page<Member>>('/api/users'),
		'Could not load the user list.'
	);
	// A library's folder is part of the library now, not a separate screen.
	// Two libraries with no folders looked exactly like two configured ones,
	// and the fix — a Folders tab — put the answer somewhere else again.
	const folders = new Resource<RootFolder>(
		() => api.get<Page<RootFolder>>('/api/root-folders'),
		'Could not load the folders.'
	);

	// The create form lives in a dialog behind "New library". Inline, it was the
	// largest thing on the tab and the first thing on it — a form used once or
	// twice in a library's life, pushing the libraries themselves below the fold.
	let creating = $state(false);
	let createError = $state('');

	let name = $state('');
	let format = $state('audiobook');
	let path = $state('');
	let busy = $state(false);
	let error = $state('');
	let fields = $state<Record<string, string>>({});

	let renamingID = $state('');
	let renameTo = $state('');

	// Which library's sharing panel is open, and who can see it. Loaded on
	// demand rather than for every library up front — the access list is one
	// query per library and most are never expanded.
	let openAccessFor = $state('');
	let access = $state<Access[]>([]);
	let accessError = $state('');

	// Adding a folder to a library that has none. Keyed by library, because the
	// form is inline on the row rather than one form at the top of a screen.
	let addingFolderTo = $state('');
	let folderPath = $state('');
	let removingFolderID = $state('');
	let showErrorsFor = $state('');

	const scans = new ScanTracker();

	$effect(() => {
		libraries.reload();
		users.reload();
		folders.reload();
		// Starts the poll loop; the teardown stops it, so leaving this tab does
		// not leave a timer re-arming against a component that is gone.
		void scans.watch();
		return () => scans.stop();
	});

	function foldersFor(libraryID: string): RootFolder[] {
		return folders.items.filter((f) => f.library_id === libraryID);
	}

	async function addFolder(event: SubmitEvent, library: Library) {
		event.preventDefault();
		const path = folderPath.trim();
		if (!path) return;
		error = '';
		try {
			await api.post('/api/root-folders', { path, library_id: library.id });
			addingFolderTo = '';
			folderPath = '';
			await folders.reload();
		} catch (err) {
			error = messageFor(err, 'Could not add the folder.');
		}
	}

	async function setFolderEnabled(folder: RootFolder, enabled: boolean) {
		error = '';
		try {
			await api.patch(`/api/root-folders/${folder.id}`, { enabled });
			await folders.reload();
		} catch (err) {
			error = messageFor(err, 'Could not change the folder.');
		}
	}

	async function removeFolder(folder: RootFolder) {
		error = '';
		try {
			await api.del(`/api/root-folders/${folder.id}`);
			removingFolderID = '';
			await folders.reload();
		} catch (err) {
			error = messageFor(err, 'Could not remove the folder.');
		}
	}

	// Whether anything in a library is mid-scan, so the row can offer Stop
	// rather than Scan without the operator having to look at each folder.
	function runningScan(library: Library) {
		for (const f of foldersFor(library.id)) {
			const s = scans.for(f.id);
			if (s?.state === 'running') return s;
		}
		return undefined;
	}

	async function create(event: SubmitEvent) {
		event.preventDefault();
		if (busy) return;
		busy = true;
		createError = '';
		fields = {};
		try {
			await api.post('/api/libraries', { name, format, path: path.trim() });
			name = '';
			path = '';
			creating = false;
			await libraries.reload();
			await folders.reload();
		} catch (err) {
			// Shown INSIDE the dialog: the tab's own error line sits behind the
			// backdrop, where a failed create would read as nothing happening.
			const problems = fieldsOf(err);
			if (problems) fields = problems;
			else createError = messageFor(err, 'Could not create the library.');
		} finally {
			busy = false;
		}
	}

	function startRename(library: Library) {
		renamingID = library.id;
		renameTo = library.name;
	}

	async function commitRename() {
		const id = renamingID;
		const next = renameTo.trim();
		if (!id || !next) return;
		try {
			await api.patch(`/api/libraries/${id}`, { name: next });
			renamingID = '';
			await libraries.reload();
		} catch (err) {
			error = messageFor(err, 'Could not rename the library.');
		}
	}

	// Two-step rather than a confirm(), because the sentence matters. "Remove"
	// reads as "delete my audiobooks" to anyone who has not thought about it,
	// and it does not: the files stay exactly where they are.
	let removingID = $state('');

	async function remove(library: Library) {
		try {
			await api.del(`/api/libraries/${library.id}`);
			removingID = '';
			if (openAccessFor === library.id) openAccessFor = '';
			await libraries.reload();
			await folders.reload();
		} catch (err) {
			error = messageFor(err, 'Could not remove the library.');
		}
	}

	async function toggleAccessPanel(library: Library) {
		if (openAccessFor === library.id) {
			openAccessFor = '';
			return;
		}
		openAccessFor = library.id;
		access = [];
		accessError = '';
		await loadAccess(library.id);
	}

	async function loadAccess(libraryID: string) {
		try {
			const page = await api.get<Page<Access>>(`/api/libraries/${libraryID}/access`);
			access = page.items;
		} catch (err) {
			accessError = messageFor(err, 'Could not load who can see this library.');
		}
	}

	async function setAccess(libraryID: string, userID: string, canManage: boolean | null) {
		accessError = '';
		try {
			await setLibraryAccess(libraryID, userID, canManage);
			await loadAccess(libraryID);
			// The admin may have just granted or revoked their OWN access,
			// which changes what the rest of the app can see.
			await libraries.reload();
		} catch (err) {
			accessError = messageFor(err, 'Could not change access.');
		}
	}

	function accessFor(userID: string): Access | undefined {
		return access.find((a) => a.user_id === userID);
	}
</script>

<section class="fs-stack fs-stack--4">
	<div class="heading">
		<h2>Libraries</h2>
		<button
			class="fs-btn"
			onclick={() => {
				createError = '';
				fields = {};
				creating = true;
			}}>New library</button
		>
	</div>
	<p class="muted">
		A library holds audiobooks or ebooks — never both. The format is fixed when you create it, so
		make one of each if you have both.
	</p>

	{#if error}
		<p class="fs-form-error" role="alert">{error}</p>
	{/if}
	{#if scans.error}
		<p class="fs-form-error" role="alert">{scans.error}</p>
	{/if}

	<Dialog bind:open={creating} title="New library">
		<!-- One field per row. Side by side, four fields of very different heights
		     wrap into a row and their labels stagger. -->
		<form class="fs-stack fs-stack--4" onsubmit={create}>
			{#if createError}
				<p class="fs-form-error" role="alert">{createError}</p>
			{/if}
			<div class="fs-field">
				<label for="lib-name">Name</label>
				<input id="lib-name" class="fs-input" bind:value={name} placeholder="Audiobooks" required />
				<FieldNote error={fields.name} />
			</div>
			<div class="fs-field">
				<label for="lib-format">Holds</label>
				<select id="lib-format" class="fs-input" bind:value={format}>
					<option value="audiobook">Audiobooks</option>
					<option value="ebook">Ebooks</option>
				</select>
				<FieldNote error={fields.format}>Fixed once the library exists.</FieldNote>
			</div>
			<div class="fs-field">
				<label for="lib-path">Folder</label>
				<input
					id="lib-path"
					class="fs-input"
					bind:value={path}
					placeholder="/media/audiobooks"
					required
				/>
				<FieldNote error={fields.path}>
					Where these books already are. It is walked and catalogued <em>in place</em> — nothing is moved,
					renamed or copied. Use the path inside the container, which should be the same as the path on
					the host.
				</FieldNote>
			</div>
			<div class="fs-actions submit">
				<button class="fs-btn fs-btn--ghost" type="button" onclick={() => (creating = false)}>
					Cancel
				</button>
				<button class="fs-btn" type="submit" disabled={busy}>
					{busy ? 'Creating…' : 'Add library'}
				</button>
			</div>
		</form>
	</Dialog>

	{#if libraries.loading}
		<GhostRows count={3} label="Loading the libraries" />
	{:else if libraries.error}
		<p class="fs-form-error" role="alert">{libraries.error}</p>
	{:else if libraries.isEmpty}
		<EmptyState compact
			>No libraries yet. Use <strong>New library</strong> to create one.</EmptyState
		>
	{:else}
		<ul class="fs-list">
			{#each libraries.items as library, index (library.id)}
				<li class="fs-card fs-deal" style="--beat: {beat(index)}">
					<div class="fs-list-row">
						{#if renamingID === library.id}
							<div class="editing">
								<input
									class="fs-input"
									aria-label="Library name"
									bind:value={renameTo}
									onkeydown={(e) => {
										if (e.key === 'Enter') commitRename();
										if (e.key === 'Escape') renamingID = '';
									}}
								/>
							</div>
							<div class="fs-actions">
								<button class="fs-btn fs-btn--compact" onclick={commitRename}>Save</button>
								<button
									class="fs-btn fs-btn--ghost fs-btn--compact"
									onclick={() => (renamingID = '')}>Cancel</button
								>
							</div>
						{:else}
							<div class="what">
								<span class="fs-name">{library.name}</span>
								<span class="muted">
									{mediumLabel(library.format, true)}
								</span>
								{#if library.is_default}
									<!-- Where new books of this format land: the first library
									     created for it. Languages moved to each person's
									     account. -->
									<StatusChip
										title="New {mediumLabel(library.format, true).toLowerCase()} are added here"
										>Default</StatusChip
									>
								{/if}
							</div>
							<div class="fs-actions">
								{#if foldersFor(library.id).some((f) => f.enabled)}
									{@const running = runningScan(library)}
									{#if running}
										<button
											class="fs-btn fs-btn--ghost fs-btn--compact"
											disabled={scans.busy[running.root_folder_id]}
											onclick={() => scans.cancel(running)}
										>
											Stop
										</button>
									{:else}
										<!-- Aimed at the LIBRARY, not at a folder. That is the unit an
										     operator thinks in — "scan my audiobooks" — and a library
										     almost always has exactly one folder, so asking which one
										     first was a question with one answer. -->
										<button
											class="fs-btn fs-btn--compact"
											disabled={scans.busy[library.id]}
											title="Picks up files that are new, changed or gone. Books already catalogued keep the decisions they have."
											onclick={() => scans.startLibrary(library.id)}
										>
											Scan for changes
										</button>
										<!-- A second button rather than a mode toggle: the two do very
										     different amounts of work, and a toggle makes the expensive
										     one reachable by accident.

										     BOTH LABELS NAME THE DIFFERENCE. "Scan now" and "Rescan
										     everything" both read as "scan my library", and "everything"
										     sounds like every FOLDER rather than every DECISION, so a
										     person wanting a full one picks the quick one, and neither
										     the button nor the finished row would say which they had
										     got. The difference that matters is not how much is
										     read, it is whether a book already on the shelf is decided
										     again. -->
										<button
											class="fs-btn fs-btn--ghost fs-btn--compact"
											disabled={scans.busy[library.id]}
											title="Re-reads every file AND re-decides every book already catalogued — the only way a change to how names are read reaches your existing shelf. Hours, not minutes."
											onclick={() => scans.startLibrary(library.id, 'full')}
										>
											Full rescan
										</button>
									{/if}
								{/if}
								<button
									class="fs-btn fs-btn--ghost fs-btn--compact"
									onclick={() => toggleAccessPanel(library)}
								>
									{openAccessFor === library.id ? 'Hide sharing' : 'Sharing'}
								</button>
								<button
									class="fs-btn fs-btn--ghost fs-btn--compact"
									onclick={() => startRename(library)}>Rename</button
								>
								<button
									class="fs-btn fs-btn--destructive fs-btn--compact"
									onclick={() => (removingID = library.id)}>Remove</button
								>
							</div>
						{/if}
					</div>

					<!-- STORAGE, as part of the library rather than on a screen of its
					     own. A library without a folder reads nothing, so where it
					     reads from is not a separate concern that happens to be
					     related — it is half of what a library IS. -->
					<div class="storage">
						{#if folders.loading}
							<p class="muted">…</p>
						{:else if foldersFor(library.id).length === 0}
							{#if addingFolderTo === library.id}
								<form class="fs-stack" onsubmit={(e) => addFolder(e, library)}>
									<div class="fs-field">
										<!-- Not "Folder": the create form above already has a field by
										     that name, and two controls with one accessible name is a
										     screen reader announcing the same thing twice. -->
										<label for="lf-{library.id}">Where these books are</label>
										<input
											id="lf-{library.id}"
											class="fs-input"
											bind:value={folderPath}
											placeholder="/media/audiobooks"
											required
										/>
										<span class="muted">
											Where these books already are. It is walked and catalogued
											<em>in place</em> — nothing is moved, renamed or copied. Use the path inside the
											container, which should be the same as the path on the host.
										</span>
									</div>
									<div class="fs-actions">
										<button class="fs-btn fs-btn--compact" type="submit">Add folder</button>
										<button
											class="fs-btn fs-btn--ghost fs-btn--compact"
											type="button"
											onclick={() => (addingFolderTo = '')}>Cancel</button
										>
									</div>
								</form>
							{:else}
								<p class="fs-form-error">
									No folder yet — this library has nowhere to read from.
									<button
										class="linkish"
										onclick={() => {
											addingFolderTo = library.id;
											folderPath = '';
										}}>Add one</button
									>
								</p>
							{/if}
						{:else}
							{#each foldersFor(library.id) as folder (folder.id)}
								{@const scan = scans.for(folder.id)}
								<div class="folder" class:disabled={!folder.enabled}>
									<div class="fs-list-row">
										<div class="what">
											<PathText path={folder.path} />
											{#if scan}
												<span class="note" class:muted={scan.state !== 'failed'}>
													{#if scan.state === 'running'}<span class="fs-working">●</span>{/if}
													{summarise(scan)}
													{#if scan.state !== 'running'}
														<span class="muted">· {ago(scan.finished_at)}</span>
													{/if}
													{#if scan.errors.length > 0}
														<button
															class="linkish"
															onclick={() =>
																(showErrorsFor = showErrorsFor === scan.id ? '' : scan.id)}
														>
															{showErrorsFor === scan.id ? 'hide' : 'show'} folders it could not read
														</button>
													{/if}
												</span>
											{:else if folder.enabled}
												<span class="muted">Never scanned</span>
											{:else}
												<span class="muted">Paused — not scanned on a schedule</span>
											{/if}
											<!-- A walk that has been asked for and is waiting for a
											     slot: two roots and one slot leaves one waiting, and the
											     row says a scan is coming. -->
											{#if folder.rescan_queued || scans.queued[folder.id]}
												<span class="note muted">
													{scans.queued[folder.id] === 'full'
														? 'Full rescan queued — it starts when the running scan finishes'
														: 'Rescan queued — it starts when the running scan finishes'}
												</span>
											{/if}
										</div>
										<div class="fs-actions">
											<button
												class="fs-btn fs-btn--ghost fs-btn--compact"
												onclick={() => setFolderEnabled(folder, !folder.enabled)}
											>
												{folder.enabled ? 'Pause' : 'Resume'}
											</button>
											<button
												class="fs-btn fs-btn--ghost fs-btn--compact"
												onclick={() => (removingFolderID = folder.id)}>Remove folder</button
											>
										</div>
									</div>

									{#if showErrorsFor === scan?.id && scan}
										<!-- Per DIRECTORY, because one unreadable folder does not
										     abandon the walk. Swallowing these is how a library
										     silently comes up short. -->
										<ul class="errors">
											{#each scan.errors as e (e.dir)}
												<li>
													<PathText path={e.dir} root={folder.path} />
													<span class="muted">{e.error}</span>
												</li>
											{/each}
										</ul>
									{/if}

									{#if removingFolderID === folder.id}
										<div class="confirm">
											<ConfirmInline
												confirm="Yes, remove it"
												onconfirm={() => removeFolder(folder)}
												oncancel={() => (removingFolderID = '')}
											>
												Stop reading from <PathText path={folder.path} />? The books catalogued from
												it stay until the next scan notices they are gone.
												<strong>No files on disk are touched.</strong>
											</ConfirmInline>
										</div>
									{/if}
								</div>
							{/each}
						{/if}
					</div>

					{#if removingID === library.id}
						<div class="confirm">
							<ConfirmInline
								confirm="Yes, remove it"
								onconfirm={() => remove(library)}
								oncancel={() => (removingID = '')}
							>
								Remove <strong>{library.name}</strong>? This forgets the library, its folders and
								who could see it. <strong>No files on disk are touched.</strong>
							</ConfirmInline>
						</div>
					{/if}

					{#if openAccessFor === library.id}
						<div class="access">
							<p class="muted">
								Access is per library and all-or-nothing within it — there is no per-book sharing.
								“Can manage” additionally allows adding folders and editing metadata.
							</p>
							{#if accessError}
								<p class="fs-form-error" role="alert">{accessError}</p>
							{/if}
							{#each users.items as user (user.id)}
								{@const granted = accessFor(user.id)}
								<LibraryGrant
									access={granted ? granted.can_manage : null}
									label="{user.display_name}'s access to {library.name}"
									onchange={(next) => setAccess(library.id, user.id, next)}
								>
									{user.display_name}
									<span class="muted">@{user.username}</span>
								</LibraryGrant>
							{/each}
						</div>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>

<style>
	.editing {
		display: flex;
		gap: var(--fs-space-2);
		flex: 1 1 auto;
		min-width: 0;
		flex-wrap: wrap;
	}

	/* --- storage, folded in from the retired Folders tab ------------------ */

	.storage {
		margin-top: var(--fs-space-4);
		padding-top: var(--fs-space-4);
		border-top: var(--fs-border);
	}
	.storage > p {
		margin: 0;
		font-size: var(--fs-size-body-sm);
	}
	.folder + .folder {
		margin-top: var(--fs-space-3);
	}
	/* Paused reads as dimmed rather than hidden — a folder that vanished when
	   you paused it would look like it had been deleted. */
	.disabled {
		opacity: 0.6;
	}
	.note {
		font-size: var(--fs-size-body-sm);
	}
	.linkish {
		background: none;
		border: none;
		padding: 0;
		margin-left: var(--fs-space-2);
		color: var(--fs-text-secondary);
		font: inherit;
		text-decoration: underline;
		cursor: pointer;
	}
	.linkish:hover {
		color: var(--fs-text-primary);
	}
	.errors {
		margin: var(--fs-space-2) 0 0;
		padding-left: var(--fs-space-4);
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-1);
		font-size: var(--fs-size-body-sm);
	}

	.heading {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--fs-space-4);
		flex-wrap: wrap;
	}
	.submit {
		justify-content: flex-end;
	}
	.confirm {
		margin-top: var(--fs-space-4);
	}
	.access {
		margin-top: var(--fs-space-4);
		padding-top: var(--fs-space-4);
		border-top: var(--fs-border);
		display: flex;
		flex-direction: column;
		gap: var(--fs-space-3);
	}
</style>

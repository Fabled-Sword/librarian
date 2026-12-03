<script lang="ts">
	import { api } from '#lib/api.ts';
	import ScrollRegion from '#lib/ScrollRegion.svelte';
	import StatusChip from '#lib/StatusChip.svelte';
	import { count, fileSize, runtime } from '#lib/format.ts';
	import { dirOf } from '#lib/paths.ts';
	import PathText from '#lib/PathText.svelte';

	/** One file in this book's grouping. */
	type BookFile = {
		id: string;
		/** Full path on the server. The DIRECTORY is the evidence when the
		    question is whether these files belong together, so it is not
		    trimmed to a basename. */
		path: string;
		/** EVERY place these bytes are filed. One file under four names is a
		    real shape in a library, and `path` alone
		    is whichever directory was scanned last. */
		paths?: string[];
		/** The library folder `path` sits under, when the server knows it. */
		root?: string;
		/** The basename, computed server-side so every client agrees. */
		name: string;
		ordinal: number;
		/**
		 * 'content' | 'bonus' | 'sample' | 'alternate_format' — what this file
		 * is TO the book. 'alternate_format' is the same book in a wrapper
		 * nothing can open: a MOBI beside the EPUB.
		 */
		role: string;
		/** The container as a person says it: "EPUB", not ".epub". */
		format?: string;
		/**
		 * Whether the app can OPEN this one. The SERVER decides — EPUB and PDF
		 * render, MOBI and AZW3 are for converting and never rendered — because
		 * a client with its own list would eventually offer to read a MOBI.
		 */
		readable?: boolean;
		duration_seconds?: number;
		size_bytes: number;
		codec?: string;
	};

	// `format` is the BOOK's format, not a file's. It gates the reading-copy
	// block: "everything that is not the read copy is a download" is true of
	// three ebook containers and catastrophic on a 416-file audiobook, which
	// would render 415 download links for the parts of one recording.
	let { bookID, format = '' }: { bookID: string; format?: string } = $props();

	let files = $state<BookFile[]>([]);
	let loaded = $state(false);
	// Collapsed by default. Hundreds of rows is a real shape for one
	// audiobook, and a page that opens two screens below its own description
	// has been reorganised by its longest section.
	let open = $state(false);

	$effect(() => {
		let cancelled = false;
		(async () => {
			try {
				const res = await api.get<{ items: BookFile[] }>(`/api/books/${bookID}/files`);
				if (!cancelled) files = res.items ?? [];
			} catch {
				// Silent, like the cover picker: a book whose file list cannot
				// be read still plays, and an error bar over a panel nobody
				// opened reports a problem about something not being looked at.
			} finally {
				if (!cancelled) loaded = true;
			}
		})();
		return () => {
			cancelled = true;
		};
	});

	// The directories these files sit in, counted across EVERY recorded path
	// rather than just the one the last scan happened to write.
	const dirs = $derived.by(() => {
		const s = new Set<string>();
		for (const f of files) for (const p of f.paths ?? [f.path]) s.add(dirOf(p));
		return [...s].sort();
	});

	// TWO different stories, and conflating them would tell neither.
	//
	// `copies` is ONE FILE existing at several paths: the same bytes filed
	// under several book names. That is a fact about the disk — something
	// wrote one payload repeatedly — and it means the reader does not own the
	// books those other names promise.
	//
	// `split` is SEVERAL FILES drawn from several directories into one book.
	// That is a fact about the GROUPING, and it is what a wrong merge looks
	// like.
	//
	// A single-file book with four paths is the first and not the second; a
	// 416-file book spanning two folders is the second and not the first.
	const copies = $derived(files.filter((f) => (f.paths?.length ?? 1) > 1));
	// Each directory's library folder, so it is shown relative to it.
	// Only where the root really is a parent: a copy filed under another
	// library keeps its path in full.
	const rootOf = $derived.by(() => {
		const m = new Map<string, string>();
		for (const f of files) {
			if (!f.root) continue;
			for (const p of f.paths ?? [f.path]) {
				if (p.startsWith(f.root.replace(/\/+$/, '') + '/')) m.set(dirOf(p), f.root);
			}
		}
		return m;
	});

	const split = $derived(files.length > 1 && dirs.length > 1);
	const folder = $derived(dirs.length === 1 ? dirs[0] : '');

	// CONTENT only. A merged book keeps the duplicate copy's files as members
	// with role 'duplicate' — that is the identity model working, and the
	// book's runtime counts only the files it plays. Summing every member instead
	// reported The Monster Men as 109.73h: two copies of a 27.5h recording, added
	// together and presented as a runtime.
	const content = $derived(files.filter((f) => f.role === 'content'));
	const total = $derived(content.reduce((n, f) => n + (f.duration_seconds ?? 0), 0));

	// Counted BY ROLE, not lumped together. A second copy of the recording and
	// a bonus interview are both "not the book", and calling them the same
	// thing would tell the reader something false about one of them.
	const extras = $derived.by(() => {
		const n = new Map<string, number>();
		for (const f of files) if (f.role !== 'content') n.set(f.role, (n.get(f.role) ?? 0) + 1);
		return [...n].sort(([a], [b]) => a.localeCompare(b));
	});

	// THE COPY YOU READ, and it is a content file that is actually openable —
	// both halves matter. A book filed as content can still be a MOBI, and some
	// books are exactly that: nothing to read, which is a
	// real state rather than an error and has to be said rather than papered
	// over with a Read button that cannot work.
	const readCopy = $derived(
		format === 'ebook' ? files.find((f) => f.role === 'content' && f.readable) : undefined
	);

	// Everything that is not the read copy. Deliberately not "everything marked
	// alternate_format": a book with no readable copy has no alternates either
	// — assigning one would claim it has a spare of something it does not have
	// at all — and those are precisely the books where a download is the only
	// way to get the book out of the app.
	const downloads = $derived(format === 'ebook' ? files.filter((f) => f.id !== readCopy?.id) : []);

	/** Bytes as a person reads them. Binary units, one decimal past a gigabyte. */
</script>

{#if loaded && files.length > 0}
	<section class="fs-section">
		<h2 class="fs-subhead">
			<button
				class="toggle"
				onclick={() => (open = !open)}
				aria-expanded={open}
				aria-controls="file-list"
			>
				<svg class:open viewBox="0 0 16 16" aria-hidden="true">
					<path d="M6 3.5 10.5 8 6 12.5" />
				</svg>
				{count(content.length, 'file')}
				{#if total > 0}<span class="muted"> · {runtime(total)}</span>{/if}
				{#each extras as [role, n] (role)}<span class="muted"> · {n} {role}</span>{/each}
			</button>
		</h2>

		{#if copies.length > 0}
			<!-- The most important thing this panel can say, so it is said
			     first and in full. These paths hold the SAME BYTES. The
			     catalogue shows one book because there is one file; the other
			     names are places that file was also written, and the books
			     they promise are not here. -->
			<p class="split">
				The same file is filed in {dirs.length} places. Only one book is real — the other names hold identical
				bytes.
			</p>
			<ul class="where">
				{#each dirs as dir (dir)}
					<li><PathText path={dir} root={rootOf.get(dir)} /></li>
				{/each}
			</ul>
		{:else if split}
			<!-- A different fault with a different fix: several files, drawn
			     from several folders, called one book. That is the shape of a
			     wrong merge and the most useful thing to know when the page
			     says "Needs review". -->
			<p class="split">Across {dirs.length} directories.</p>
			<ul class="where">
				{#each dirs as dir (dir)}
					<li><PathText path={dir} root={rootOf.get(dir)} /></li>
				{/each}
			</ul>
		{:else if folder}
			<p class="folder"><PathText path={folder} root={rootOf.get(folder)} /></p>
		{/if}

		{#if format === 'ebook' && files.length > 0}
			<!-- OUTSIDE the collapsible list. The file rows are for checking a
			     grouping and are rightly folded away; which copy you read and
			     what you can take with you are what you came for. -->
			<p class="reading muted">
				{#if readCopy}
					Reading copy: <strong>{readCopy.format}</strong>
				{:else}
					<strong class="none">No readable copy.</strong>
					MOBI and AZW3 have to be converted before they can be opened.
				{/if}
			</p>
			{#if downloads.length > 0}
				<ul class="downloads">
					{#each downloads as f (f.id)}
						<li>
							<!-- A real link, not a path printed as text. The server
							     sends Content-Disposition: attachment, so the
							     `download` attribute is belt-and-braces rather than
							     the mechanism — a MOBI has no registered media type
							     and used to save only because nothing could sniff
							     it. -->
							<a
								class="fs-btn fs-btn--ghost fs-btn--compact"
								href={`/api/media/${f.id}/download`}
								download
							>
								Download {f.format || f.name}
								<span class="muted">{fileSize(f.size_bytes)}</span>
							</a>
						</li>
					{/each}
				</ul>
			{/if}
		{/if}

		{#if open}
			<!-- A 416-file book scrolls inside its own panel instead of burying
			     the rest of the page. -->
			<ScrollRegion label="Files">
				<ol id="file-list">
					{#each files as f (f.id)}
						<li>
							<span class="n">{f.ordinal + 1}</span>
							<span class="name" title={f.path}>{f.name}</span>
							{#if f.role !== 'content'}
								<!-- Only when it is NOT content. A role badge on every
							     row of a 416-file book would be 416 repetitions of
							     "yes, this is the book" — the exception is the
							     whole information. -->
								<StatusChip>{f.role}</StatusChip>
							{/if}
							<span class="meta">
								{#if f.duration_seconds}{runtime(f.duration_seconds)} ·
								{/if}{fileSize(f.size_bytes)}
							</span>
						</li>
					{/each}
				</ol>
			</ScrollRegion>
		{/if}
	</section>
{/if}

<style>
	.toggle {
		display: flex;
		align-items: center;
		gap: var(--fs-space-2);
		padding: 0;
		border: none;
		background: none;
		color: inherit;
		font: inherit;
		cursor: pointer;
	}
	.toggle:focus-visible {
		outline: none;
		box-shadow: var(--fs-focus-ring);
		border-radius: var(--fs-radius-sm);
	}
	.toggle svg {
		width: 0.75rem;
		height: 0.75rem;
		fill: none;
		stroke: var(--fs-text-secondary);
		stroke-width: 2;
		stroke-linecap: round;
		stroke-linejoin: round;
		transition: transform var(--fs-dur-fast) var(--fs-ease);
	}
	.toggle svg.open {
		transform: rotate(90deg);
	}
	@media (prefers-reduced-motion: reduce) {
		.toggle svg {
			transition: none;
		}
	}

	.folder,
	.split {
		margin: var(--fs-space-2) 0 0;
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
		/* A long path wraps rather than pushing the page sideways. break-all
		   because a media path has no spaces to break at. */
		word-break: break-all;
	}
	.split {
		color: var(--fs-accent);
	}

	.reading {
		margin: var(--fs-space-2) 0 0;
	}
	.reading .none {
		color: var(--fs-accent);
	}

	.downloads {
		margin: var(--fs-space-2) 0 0;
		padding: 0;
		list-style: none;
		display: flex;
		/* Wraps rather than scrolling sideways: four formats is the most this
		   library holds for one book, and they are short. */
		flex-wrap: wrap;
		gap: var(--fs-space-2);
	}
	.downloads a {
		text-decoration: none;
	}
	.downloads .muted {
		margin-left: var(--fs-space-2);
		color: var(--fs-text-secondary);
		font-variant-numeric: tabular-nums;
	}

	.where {
		margin: var(--fs-space-2) 0 0;
		padding: 0;
		list-style: none;
		font-size: var(--fs-size-body-sm);
		color: var(--fs-text-secondary);
	}
	.where li {
		padding: var(--fs-space-1) 0;
		/* A media path has no spaces to break at, so it wraps mid-token rather
		   than pushing the page sideways. */
		word-break: break-all;
	}

	ol {
		margin: var(--fs-space-3) 0 0;
		padding: 0;
		list-style: none;
		display: flex;
		flex-direction: column;
	}

	li {
		display: flex;
		align-items: baseline;
		gap: var(--fs-space-2);
		padding: var(--fs-space-1) 0;
		font-size: var(--fs-size-body-sm);
		border-bottom: var(--fs-border);
	}
	li:last-child {
		border-bottom: none;
	}

	.n {
		flex: none;
		min-width: 2.5ch;
		text-align: right;
		color: var(--fs-text-secondary);
		font-variant-numeric: tabular-nums;
	}
	.name {
		flex: 1 1 auto;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.meta {
		flex: none;
		color: var(--fs-text-secondary);
		font-variant-numeric: tabular-nums;
	}
</style>

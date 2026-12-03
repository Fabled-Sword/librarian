<script lang="ts">
	import EmptyState from '#lib/EmptyState.svelte';
	import FilterChips from '#lib/FilterChips.svelte';
	import { api, messageFor, type Page } from '#lib/api.ts';
	import GhostTiles from '#lib/GhostTiles.svelte';
	import NoLibraries from '#lib/NoLibraries.svelte';
	import PageHeader from '#lib/PageHeader.svelte';
	import SeriesShelf from '#lib/SeriesShelf.svelte';
	import Shelf from '#lib/Shelf.svelte';
	import UpNextShelf from '#lib/UpNextShelf.svelte';
	import type { Book } from '#lib/catalogue.svelte.ts';
	import { session } from '#lib/session.svelte.ts';
	import { ShelfLibraries } from '#lib/shelflibraries.svelte.ts';
	import { plural } from '#lib/format.ts';

	// HOME: A PAGE FOR STARTING TO READ, not a list of the library. The whole
	// shelf is browsed in the Library; here are the books to pick up next.

	// ONE LIBRARY AT A TIME. There is no "everything" view: an audiobook and an
	// ebook of the same title are two editions of one work, and showing them
	// side by side reads as a duplicate rather than as a choice of format.

	const shelves = new ShelfLibraries();
	void shelves.load();
	const libraries = $derived(shelves.list);
	const librariesLoading = $derived(!shelves.loaded);
	const librariesError = $derived(shelves.error);
	// The library chosen on this page; until one is, the one open last, else
	// the first. A remembered library that is gone (renamed, removed, access
	// revoked) falls through to the first rather than to an empty view.
	let chosen = $state('');
	const libraryID = $derived(shelves.pick(chosen));

	// Whether the open library holds any book at all — the one thing the page
	// still needs the shelf for, to tell "nothing scanned yet" from a library
	// whose every shelf happens to be empty for this reader. null while asked.
	let holds = $state<boolean | null>(null);
	let holdsError = $state('');

	$effect(() => {
		if (librariesLoading) return;
		const id = libraryID;
		let cancelled = false;
		holds = null;
		holdsError = '';
		(async () => {
			try {
				const url = id ? `/api/books?library_id=${encodeURIComponent(id)}` : '/api/books';
				const res = await api.get<Page<Book>>(url);
				if (!cancelled) holds = res.items.length > 0;
			} catch (err) {
				if (cancelled) return;
				holdsError = messageFor(err, 'Could not load your books.');
				holds = false;
			}
		})();
		return () => {
			cancelled = true;
		};
	});

	function filterBy(id: string) {
		if (libraryID === id) return;
		chosen = id;
		shelves.choose(id);
	}
</script>

<svelte:head>
	<title>Home · Fabled Librarian</title>
</svelte:head>

<!-- No search box of its own: the navbar's search is the one search, and
     it lists this shelf first. -->
<PageHeader title="Home" inNavbar />

{#if librariesError}
	<p class="fs-form-error" role="alert">{librariesError}</p>
{/if}

{#if libraries.length > 1}
	<FilterChips
		label="Choose a library"
		choices={libraries.map((l) => ({ id: l.id, label: l.name }))}
		chosen={libraryID}
		onchoose={filterBy}
	/>
{/if}

<!-- The first shelf that can hold anything. It draws nothing at all when
     empty, which is the rule a person asked for: a section with no content
     does not appear. It follows the library chosen above, so choosing
     audiobooks also chooses what to pick up again; and it waits for that
     choice, or it would show every library's books and then snap to one. -->
{#if !librariesLoading}
	<Shelf
		title="Continuing"
		endpoint={libraryID
			? `/api/continuing?library_id=${encodeURIComponent(libraryID)}`
			: '/api/continuing'}
	/>
{/if}

<!-- The next book in each series being read through — after
     Continuing, because it is what comes after it: the book being read, then
     the one after. Drawn only when it holds something. -->
{#if libraryID}
	<UpNextShelf {libraryID} />
{/if}

<!-- What arrived in the open library in the last thirty days, newest first —
     books land without anyone pressing anything, and this is where a
     reader sees them. Like Continuing, drawn only when it holds something. -->
{#if libraryID}
	<Shelf
		title="New arrivals"
		endpoint={`/api/new-arrivals?library_id=${encodeURIComponent(libraryID)}`}
	/>
{/if}

<!-- Every series with a book in the open library, the one whose newest book
     arrived most recently first. Drawn only when it holds something. -->
{#if libraryID}
	<SeriesShelf {libraryID} />
{/if}

{#if holdsError}
	<p class="fs-form-error" role="alert">{holdsError}</p>
{:else if librariesLoading || holds === null}
	<GhostTiles count={12} label="Loading the library" />
{:else if !holds}
	<!-- Three different nothings, and telling them apart is the whole value of
	     this state: no libraries at all, libraries that have never been
	     scanned, or an account with no access. Each has a different next step
	     and only one of them is a problem. -->
	{#if libraries.length === 0}
		<NoLibraries />
	{:else if session.user?.is_admin}
		<EmptyState title="Nothing scanned yet">
			You have {plural(libraries.length, 'a library', 'libraries')}, but no books have been
			catalogued. Scanning walks the folder and reads what is there.
			{#snippet action()}
				<a class="fs-btn" href="/settings?tab=libraries">Scan a library</a>
			{/snippet}
		</EmptyState>
	{:else}
		<EmptyState title="No books yet">This library has not been scanned.</EmptyState>{/if}
{:else if libraryID}
	<!-- Books to START: a fresh random draw each visit of standalones and
	     firsts in series, from worlds this reader has not begun. A grid,
	     because it is the foot of the page and has the width to itself. -->
	<Shelf
		title="Suggestions"
		layout="grid"
		endpoint={`/api/suggestions?library_id=${encodeURIComponent(libraryID)}`}
	/>
{/if}

// The Library's tabs, in the order they are drawn. /library opens the first.

export type LibraryTab = 'books' | 'authors' | 'series' | 'narrators';

export const LIBRARY_TABS: { id: LibraryTab; label: string; href: string }[] = [
	{ id: 'books', label: 'Books', href: '/library/books' },
	{ id: 'authors', label: 'Authors', href: '/library/authors' },
	{ id: 'series', label: 'Series', href: '/library/series' },
	{ id: 'narrators', label: 'Narrators', href: '/library/narrators' }
];

/** The tab a Library address is under: its first segment after /library. */
export function libraryTab(path: string): LibraryTab {
	const segment = path.split('/')[2] ?? '';
	return LIBRARY_TABS.find((t) => t.id === segment)?.id ?? LIBRARY_TABS[0].id;
}

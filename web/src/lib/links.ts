// Where each thing on the shelf has its page. Every title and name in the app
// links through these, so a reader can walk from any book, author or series
// to any other, and a page that moves is one change here.

const at = (id: string) => encodeURIComponent(id);

/** A copy's page. A book's page is its copy's: the edition you hold. */
export function bookHref(editionID: string): string {
	return `/books/${at(editionID)}`;
}

/** The reader, open at your place in an ebook. */
export function readHref(editionID: string): string {
	return `/books/${at(editionID)}/read`;
}

/** Your highlights and notes in a book, as one Markdown file to download. */
export function notesDownloadHref(editionID: string): string {
	return `/api/books/${at(editionID)}/notes.md`;
}

/** An author's page in the Library: their books by format, then by series. */
export function authorHref(personID: string): string {
	return `/library/authors/${at(personID)}`;
}

/** A narrator's page in the Library: the books they read, by series. */
export function narratorHref(personID: string): string {
	return `/library/narrators/${at(personID)}`;
}

/** A series' page in the Library: every book in it, in reading order. */
export function seriesHref(seriesID: string): string {
	return `/library/series/${at(seriesID)}`;
}

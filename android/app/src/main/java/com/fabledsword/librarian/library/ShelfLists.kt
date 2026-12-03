package com.fabledsword.librarian.library

import com.fabledsword.librarian.api.AuthorRow
import com.fabledsword.librarian.api.Book
import com.fabledsword.librarian.api.CatalogueApi
import com.fabledsword.librarian.api.LibraryApi
import com.fabledsword.librarian.api.Page
import com.fabledsword.librarian.api.SeriesStack
import javax.inject.Inject

/**
 * The Library tabs' lists, a page at a time: every book, author, narrator and series on
 * the shelf. Each page's next page is 0 once the list has ended. Always the
 * server's answer, never a kept one: a list read as it scrolls has no page to
 * keep.
 */
class ShelfLists
    @Inject
    constructor(
        private val library: LibraryApi,
        private val catalogue: CatalogueApi,
    ) {
        /** One page of a library's books, narrowed to [state] and ordered by [sort] when they are given. */
        suspend fun books(
            libraryId: String,
            page: Int,
            state: String?,
            sort: String?,
        ): Load<Page<Book>> = load { library.books(libraryId, page, state, sort) }

        /** One page of every author on the shelf. */
        suspend fun authors(page: Int): Load<Page<AuthorRow>> = load { catalogue.authors(page = page) }

        /** One page of every narrator on the shelf. */
        suspend fun narrators(page: Int): Load<Page<AuthorRow>> = load { catalogue.narrators(page = page) }

        /** One page of a library's series, narrowed to [state] and ordered by [sort] when they are given. */
        suspend fun series(
            libraryId: String,
            page: Int,
            state: String?,
            sort: String?,
        ): Load<Page<SeriesStack>> = load { library.seriesShelf(libraryId, page, state, sort) }
    }

package com.fabledsword.librarian.library

import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.AuthorBook
import com.fabledsword.librarian.api.AuthorDetail
import com.fabledsword.librarian.api.AuthorRow
import com.fabledsword.librarian.api.Book
import com.fabledsword.librarian.api.BookDetail
import com.fabledsword.librarian.api.CatalogueApi
import com.fabledsword.librarian.api.Library
import com.fabledsword.librarian.api.LibraryApi
import com.fabledsword.librarian.api.RatingChange
import com.fabledsword.librarian.api.ReadingApi
import com.fabledsword.librarian.api.SeriesDetail
import com.fabledsword.librarian.api.SeriesHit
import com.fabledsword.librarian.api.SeriesStack
import com.fabledsword.librarian.api.ShelfHit
import com.fabledsword.librarian.api.UpNext
import com.fabledsword.librarian.api.apiCall
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import javax.inject.Inject

/** Something asked of the server: on its way, here, or not coming, with words for the reader. */
sealed interface Load<out T> {
    data object Loading : Load<Nothing>

    data class Ready<T>(
        val value: T,
    ) : Load<T>

    data class Failed(
        val message: String,
    ) : Load<Nothing>
}

suspend fun <T> load(block: suspend () -> T): Load<T> =
    try {
        Load.Ready(apiCall { block() })
    } catch (failure: ApiFailure) {
        Load.Failed(failure.message.orEmpty())
    }

/**
 * The open library's shelves, in the web's order. A shelf that could not be
 * read is empty, and [problem] says why; one bad shelf does not hide the rest.
 */
data class Shelves(
    val continuing: List<Book> = emptyList(),
    val upNext: List<UpNext> = emptyList(),
    val newArrivals: List<Book> = emptyList(),
    val series: List<SeriesStack> = emptyList(),
    val suggestions: List<Book> = emptyList(),
    val problem: String? = null,
) {
    val isEmpty: Boolean
        get() =
            continuing.isEmpty() &&
                upNext.isEmpty() &&
                newArrivals.isEmpty() &&
                series.isEmpty() &&
                suggestions.isEmpty()
}

data class AuthorPage(
    val author: AuthorDetail,
    val books: List<AuthorBook>,
)

data class SearchResults(
    val shelf: List<ShelfHit> = emptyList(),
    val authors: List<AuthorRow> = emptyList(),
    val series: List<SeriesHit> = emptyList(),
    val narrators: List<AuthorRow> = emptyList(),
) {
    val isEmpty: Boolean
        get() = shelf.isEmpty() && authors.isEmpty() && series.isEmpty() && narrators.isEmpty()
}

class LibraryRepository
    @Inject
    constructor(
        private val library: LibraryApi,
        private val catalogue: CatalogueApi,
        private val reading: ReadingApi,
    ) {
        suspend fun libraries(): Load<List<Library>> = load { library.libraries().items }

        suspend fun shelves(libraryId: String): Shelves =
            coroutineScope {
                val continuing = async { load { library.continuing(libraryId).items } }
                val upNext = async { load { library.upNext(libraryId).items } }
                val newArrivals = async { load { library.newArrivals(libraryId).items } }
                val series = async { load { library.seriesShelf(libraryId).items } }
                val suggestions = async { load { library.suggestions(libraryId).items } }
                val all = listOf(continuing, upNext, newArrivals, series, suggestions).map { it.await() }
                Shelves(
                    continuing = continuing.await().orEmpty(),
                    upNext = upNext.await().orEmpty(),
                    newArrivals = newArrivals.await().orEmpty(),
                    series = series.await().orEmpty(),
                    suggestions = suggestions.await().orEmpty(),
                    problem = all.filterIsInstance<Load.Failed>().firstOrNull()?.message,
                )
            }

        suspend fun book(editionId: String): Load<BookDetail> = load { catalogue.book(editionId) }

        /** The book as the server left it after marking it read, or unread. */
        suspend fun finished(
            book: BookDetail,
            read: Boolean,
        ): Load<BookDetail> =
            load {
                val now = if (read) reading.finish(book.id) else reading.unfinish(book.id)
                book.copy(
                    finished = now.finished,
                    finishedAt = now.finishedAt,
                    timesFinished = now.timesFinished,
                    // Finishing a book is not giving up on it; the server has cleared that.
                    didNotFinish = if (now.finished) false else book.didNotFinish,
                )
            }

        suspend fun gaveUp(
            book: BookDetail,
            gaveUp: Boolean,
        ): Load<BookDetail> =
            load {
                val now = if (gaveUp) reading.giveUp(book.id) else reading.resume(book.id)
                book.copy(didNotFinish = now.didNotFinish)
            }

        /** Null takes the rating away. */
        suspend fun rated(
            book: BookDetail,
            stars: Double?,
        ): Load<BookDetail> = load { book.copy(myRating = reading.rate(book.id, RatingChange(stars))) }

        suspend fun author(personId: String): Load<AuthorPage> =
            load {
                coroutineScope {
                    val author = async { catalogue.author(personId) }
                    AuthorPage(author.await(), catalogue.authorBooks(personId).items)
                }
            }

        /** A narrator and the books they read, in an author's page's shape. */
        suspend fun narrator(personId: String): Load<AuthorPage> =
            load {
                coroutineScope {
                    val narrator = async { catalogue.narrator(personId) }
                    AuthorPage(narrator.await(), catalogue.narratorBooks(personId).items)
                }
            }

        suspend fun series(seriesId: String): Load<SeriesDetail> = load { library.series(seriesId) }

        /** The web's navbar search: what is on the shelf, its authors, its narrators, its series. */
        suspend fun search(q: String): Load<SearchResults> =
            load {
                coroutineScope {
                    val shelf = async { catalogue.shelfSearch(q).items }
                    val authors = async { catalogue.authors(q = q).items }
                    val series = async { catalogue.seriesSearch(q).items }
                    val narrators = async { catalogue.narrators(q = q).items }
                    SearchResults(shelf.await(), authors.await(), series.await(), narrators.await())
                }
            }
    }

private fun <T> Load<List<T>>.orEmpty(): List<T> = (this as? Load.Ready)?.value.orEmpty()

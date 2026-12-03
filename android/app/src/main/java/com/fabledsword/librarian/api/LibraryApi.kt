package com.fabledsword.librarian.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import retrofit2.http.GET
import retrofit2.http.Path
import retrofit2.http.Query

/** The reader's shelves, as the web's Library page reads them. */
interface LibraryApi {
    @GET("api/libraries")
    suspend fun libraries(): Page<Library>

    @GET("api/continuing")
    suspend fun continuing(
        @Query("library_id") libraryId: String,
    ): Page<Book>

    @GET("api/up-next")
    suspend fun upNext(
        @Query("library_id") libraryId: String,
    ): Page<UpNext>

    @GET("api/new-arrivals")
    suspend fun newArrivals(
        @Query("library_id") libraryId: String,
    ): Page<Book>

    /**
     * A library's series a page at a time: newest arrival first, or by name
     * when [sort] is "name", and only those in [state] for this reader.
     */
    @GET("api/series-shelf")
    suspend fun seriesShelf(
        @Query("library_id") libraryId: String,
        @Query("page") page: Int = 0,
        @Query("state") state: String? = null,
        @Query("sort") sort: String? = null,
    ): Page<SeriesStack>

    /** One series, every place in it in reading order, with the copies held at each. */
    @GET("api/series/{id}")
    suspend fun series(
        @Path("id") seriesId: String,
    ): SeriesDetail

    @GET("api/suggestions")
    suspend fun suggestions(
        @Query("library_id") libraryId: String,
    ): Page<Book>

    /**
     * A library's books, a page at a time: A to Z, or in [sort]'s order, and
     * only those in [state] for this reader when it is given.
     */
    @GET("api/books")
    suspend fun books(
        @Query("library_id") libraryId: String,
        @Query("page") page: Int = 0,
        @Query("state") state: String? = null,
        @Query("sort") sort: String? = null,
    ): Page<Book>

    /** A series' books on the shelf, in one medium. */
    @GET("api/series/{id}/books")
    suspend fun seriesBooks(
        @Path("id") seriesId: String,
        @Query("format") format: String,
    ): Page<Book>
}

/** A list answer. `next_page` is absent on the last page. */
@Serializable
data class Page<T>(
    val items: List<T> = emptyList(),
    @SerialName("next_page") val nextPage: Int? = null,
)

/** A library is one medium: the reader picks which one is open, as the web's chips do. */
@Serializable
data class Library(
    val id: String,
    val name: String,
    val format: String,
)

/** An edition on the shelf, as every shelf lists one. */
@Serializable
data class Book(
    val id: String,
    val title: String,
    val format: String = "",
    @SerialName("runtime_seconds") val runtimeSeconds: Long? = null,
    val authors: List<String> = emptyList(),
    @SerialName("cover_url") val coverUrl: String? = null,
    /** On Continuing only: how far through, as a percentage, 0 to 100. */
    @SerialName("progress_pct") val progress: Double? = null,
    val series: List<SeriesPlace> = emptyList(),
)

@Serializable
data class SeriesPlace(
    val id: String,
    val name: String = "",
    val position: String = "",
)

@Serializable
data class Ref(
    val id: String,
    val name: String = "",
)

/**
 * The next book of a series being read. A work, not an edition: it may not be
 * on the shelf yet, and then there is no book page to open.
 */
@Serializable
data class UpNext(
    val series: Ref,
    val position: String = "",
    /** The book's work; empty for a gap, a place the series lists that no book here stands at. */
    @SerialName("work_id") val workId: String = "",
    val title: String,
    @SerialName("cover_url") val coverUrl: String? = null,
    /** The edition on the shelf, when this library has the book; absent for a book not here and for a gap. */
    val book: Book? = null,
)

/** A series' page: its places in reading order, the next one to read, and the series its books are also in. */
@Serializable
data class SeriesDetail(
    val id: String,
    val name: String,
    val author: Ref? = null,
    val books: Int = 0,
    // How many places in the series the reader holds no book at.
    val gaps: Int = 0,
    val volumes: List<SeriesVolume> = emptyList(),
    val next: SeriesVolume? = null,
    @SerialName("also_in") val alsoIn: List<Ref> = emptyList(),
)

/** One place in a series: its position as the source wrote it, its book, and each copy held of it. */
@Serializable
data class SeriesVolume(
    val position: String = "",
    @SerialName("work_id") val workId: String = "",
    val title: String,
    val copies: List<SeriesCopy> = emptyList(),
    val finished: Boolean = false,
    // A gap: a book of the series not in the reader's library, with no copies.
    val absent: Boolean = false,
    @SerialName("cover_url") val coverUrl: String? = null,
)

/**
 * A copy at one place in a series. [holdsWorks] above one is an omnibus,
 * which stands at each place it holds. [state] is unread, in_progress,
 * finished or gave_up.
 */
@Serializable
data class SeriesCopy(
    val id: String,
    val title: String,
    val format: String = "",
    @SerialName("runtime_seconds") val runtimeSeconds: Long? = null,
    val authors: List<String> = emptyList(),
    @SerialName("cover_url") val coverUrl: String? = null,
    @SerialName("progress_pct") val progress: Double? = null,
    @SerialName("holds_works") val holdsWorks: Int = 1,
    val state: String = "unread",
) {
    /** The copy as a shelf's book, for the rows and covers that draw one. */
    fun asBook(): Book = Book(id, title, format, runtimeSeconds, authors, coverUrl, progress)
}

/** A series on the series shelf, with the book to pick up next. */
@Serializable
data class SeriesStack(
    val id: String,
    val name: String,
    val author: Ref? = null,
    val books: Int = 0,
    val next: Book? = null,
)

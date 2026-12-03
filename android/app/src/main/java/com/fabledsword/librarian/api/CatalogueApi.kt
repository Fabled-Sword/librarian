package com.fabledsword.librarian.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import retrofit2.http.GET
import retrofit2.http.Path
import retrofit2.http.Query

/** A book's page, an author's, and searching the shelf for either. */
interface CatalogueApi {
    @GET("api/books/{id}")
    suspend fun book(
        @Path("id") editionId: String,
    ): BookDetail

    /** Editions on this reader's shelf, found by title, author or narrator. */
    @GET("api/search")
    suspend fun shelfSearch(
        @Query("q") q: String,
    ): Page<ShelfHit>

    /** The shelf's series, found by name. */
    @GET("api/series")
    suspend fun seriesSearch(
        @Query("q") q: String,
    ): Page<SeriesHit>

    /**
     * The authors of the books on this reader's shelf, alphabetically: all of
     * them a [page] at a time, or those whose name holds [q].
     */
    @GET("api/authors")
    suspend fun authors(
        @Query("q") q: String? = null,
        @Query("page") page: Int? = null,
    ): Page<AuthorRow>

    @GET("api/authors/{id}")
    suspend fun author(
        @Path("id") personId: String,
    ): AuthorDetail

    @GET("api/authors/{id}/books")
    suspend fun authorBooks(
        @Path("id") personId: String,
    ): Page<AuthorBook>

    /**
     * The narrators of the audiobooks on this reader's shelf, alphabetically:
     * all of them a [page] at a time, or those whose name holds [q]. In an
     * author's shapes, so a narrator is drawn as an author is.
     */
    @GET("api/narrators")
    suspend fun narrators(
        @Query("q") q: String? = null,
        @Query("page") page: Int? = null,
    ): Page<AuthorRow>

    @GET("api/narrators/{id}")
    suspend fun narrator(
        @Path("id") personId: String,
    ): AuthorDetail

    /** The books one narrator read that this reader can open, each opening the recording in their voice. */
    @GET("api/narrators/{id}/books")
    suspend fun narratorBooks(
        @Path("id") personId: String,
    ): Page<AuthorBook>
}

@Serializable
data class BookDetail(
    val id: String,
    val title: String,
    val subtitle: String? = null,
    val format: String = "",
    @SerialName("runtime_seconds") val runtimeSeconds: Long? = null,
    val authors: List<String> = emptyList(),
    @SerialName("author_links") val authorLinks: List<Ref> = emptyList(),
    val narrators: List<String> = emptyList(),
    @SerialName("narrator_links") val narratorLinks: List<Ref> = emptyList(),
    val series: List<SeriesPlace> = emptyList(),
    @SerialName("cover_url") val coverUrl: String? = null,
    val description: String? = null,
    @SerialName("published_year") val publishedYear: Int? = null,
    /** The same work in the reader's other media. */
    val copies: List<Copy> = emptyList(),
    val finished: Boolean = false,
    @SerialName("finished_at") val finishedAt: String? = null,
    @SerialName("times_finished") val timesFinished: Int = 0,
    @SerialName("did_not_finish") val didNotFinish: Boolean = false,
    /** Absent when this reader cannot rate; a rating of 0 is "not rated yet". */
    @SerialName("my_rating") val myRating: MyRating? = null,
)

/** Half stars, 0.5 to 5; 0 is none. Kept on the book, not the copy, and sent on to Hardcover. */
@Serializable
data class MyRating(
    val rating: Double = 0.0,
)

@Serializable
data class Copy(
    val id: String,
    val format: String,
)

@Serializable
data class ShelfHit(
    @SerialName("edition_id") val editionId: String,
    val format: String = "",
    val title: String,
    val authors: List<String> = emptyList(),
)

@Serializable
data class SeriesHit(
    val id: String,
    val name: String,
    @SerialName("author_name") val authorName: String = "",
    val books: Int = 0,
)

@Serializable
data class AuthorRow(
    val id: String,
    val name: String,
    val portrait: String? = null,
)

@Serializable
data class AuthorDetail(
    val id: String,
    val name: String,
    val portrait: String? = null,
    /** How many of their books this reader can open. */
    val books: Int = 0,
)

/** One of an author's books on this reader's shelf, and the copy it opens. */
@Serializable
data class AuthorBook(
    val id: String,
    val title: String,
    val subtitle: String? = null,
    val released: String? = null,
    val series: String? = null,
    @SerialName("series_position") val seriesPosition: String? = null,
    @SerialName("series_id") val seriesId: String? = null,
    /** The media on this reader's shelf. */
    val formats: List<String> = emptyList(),
    @SerialName("edition_id") val editionId: String? = null,
)

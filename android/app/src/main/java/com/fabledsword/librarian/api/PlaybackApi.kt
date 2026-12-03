package com.fabledsword.librarian.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import retrofit2.http.Body
import retrofit2.http.DELETE
import retrofit2.http.GET
import retrofit2.http.POST
import retrofit2.http.PUT
import retrofit2.http.Path

/** The player's reads, what to play and where you were, and its writes: the place, and bookmarks. */
interface PlaybackApi {
    @GET("api/books/{id}/tracks")
    suspend fun tracks(
        @Path("id") editionId: String,
    ): Tracks

    /** A book never started answers seconds 0, not a 404. */
    @GET("api/books/{id}/position")
    suspend fun position(
        @Path("id") editionId: String,
    ): Position

    /**
     * Last writer wins by [PositionWrite.at]. A write older than what is
     * stored is answered with the stored position, which the player adopts.
     */
    @PUT("api/books/{id}/position")
    suspend fun setPosition(
        @Path("id") editionId: String,
        @Body position: PositionWrite,
    ): Position

    /** The reader's own bookmarks in this book, in book order. */
    @GET("api/books/{id}/bookmarks")
    suspend fun bookmarks(
        @Path("id") editionId: String,
    ): Bookmarks

    /** A place already marked is the same bookmark, renamed. */
    @POST("api/books/{id}/bookmarks")
    suspend fun addBookmark(
        @Path("id") editionId: String,
        @Body mark: BookmarkWrite,
    ): Bookmark

    @DELETE("api/books/{id}/bookmarks/{mark}")
    suspend fun removeBookmark(
        @Path("id") editionId: String,
        @Path("mark") markId: String,
    )

    /** Links a speaker can fetch with no session, for every file of a book at one speed. */
    @POST("api/cast/links")
    suspend fun castLinks(
        @Body request: CastLinksRequest,
    ): CastLinks
}

@Serializable
data class CastLinksRequest(
    @SerialName("book_id") val bookId: String,
    /** Where the speaker starts, which sets how long the links live. */
    @SerialName("from_seconds") val fromSeconds: Double,
    val speed: Float,
    /** The MIME types the speaker says it plays; any other file is rendered for it. */
    val accepts: List<String>,
)

@Serializable
data class CastLinks(
    val speed: String = "1",
    val exp: Long = 0,
    val tracks: List<CastTrack> = emptyList(),
)

@Serializable
data class CastTrack(
    @SerialName("file_id") val fileId: String,
    @SerialName("start_seconds") val startSeconds: Double = 0.0,
    val parts: List<CastPart> = emptyList(),
)

/**
 * One link: a stretch of one file. [from] and [seconds] are in the file's own
 * time; [renderedSeconds] is how long the speaker takes to play it.
 */
@Serializable
data class CastPart(
    val url: String,
    val mime: String,
    val rendered: Boolean = false,
    val from: Double = 0.0,
    val seconds: Double = 0.0,
    @SerialName("rendered_seconds") val renderedSeconds: Double = 0.0,
)

@Serializable
data class Bookmarks(
    val bookmarks: List<Bookmark> = emptyList(),
)

/**
 * A place the reader marked. In a recording, kind "seconds" with the second in
 * [value] — or, for one made offline and not yet sent, in [sentSeconds], which
 * is what the phone sent and kept until the server answers.
 */
@Serializable
data class Bookmark(
    val id: String,
    val kind: String = "",
    val value: String = "",
    val label: String = "",
    val fraction: Double? = null,
    @SerialName("seconds") val sentSeconds: Double? = null,
    @SerialName("created_at") val createdAt: String = "",
) {
    /** The second marked, or null for a reader's place in an ebook. */
    val at: Double?
        get() = if (kind == SECONDS) value.toDoubleOrNull() ?: sentSeconds else null

    companion object {
        const val SECONDS = "seconds"
    }
}

/** A bookmark at a second; [label] names it, by default the chapter it is in. */
@Serializable
data class BookmarkWrite(
    val kind: String,
    val seconds: Double,
    val label: String? = null,
    val fraction: Double? = null,
)

@Serializable
data class Tracks(
    val tracks: List<Track> = emptyList(),
    val chapters: List<Chapter> = emptyList(),
)

/** One audio file, placed on the book's timeline at [startSeconds]. */
@Serializable
data class Track(
    val id: String,
    val ordinal: Int = 0,
    @SerialName("stream_url") val streamUrl: String,
    @SerialName("start_seconds") val startSeconds: Double = 0.0,
    @SerialName("duration_seconds") val durationSeconds: Double = 0.0,
    val codec: String = "",
    @SerialName("size_bytes") val sizeBytes: Long = 0,
    /** Kilobits a second, as the scan read it; 0 when it read none. */
    @SerialName("bitrate_kbps") val bitrateKbps: Int = 0,
)

/** On the book's timeline, across tracks. */
@Serializable
data class Chapter(
    val ordinal: Int = 0,
    val title: String = "",
    @SerialName("start_seconds") val startSeconds: Double = 0.0,
    @SerialName("end_seconds") val endSeconds: Double = 0.0,
)

@Serializable
data class Position(
    val kind: String = "seconds",
    val value: String = "0",
    val seconds: Double = 0.0,
    @SerialName("progress_pct") val progressPct: Double = 0.0,
    @SerialName("updated_at") val updatedAt: String = "",
)

@Serializable
data class PositionWrite(
    val seconds: Double,
    /** A percentage, 0 to 100. */
    @SerialName("progress_pct") val progressPct: Double,
    /** Where you are in words, for the Continuing shelf: the chapter's title. */
    val label: String? = null,
    /** This save ends a stretch of listening, which sends it to Hardcover at once. */
    val stopped: Boolean = false,
    /** When the position was observed, RFC 3339, so a late write cannot beat a newer one. */
    val at: String? = null,
)

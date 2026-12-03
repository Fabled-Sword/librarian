package com.fabledsword.librarian.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import retrofit2.http.Body
import retrofit2.http.DELETE
import retrofit2.http.POST
import retrofit2.http.PUT
import retrofit2.http.Path

/**
 * What a reader says about a book: read it, gave up on it, how good it was.
 * Each answers with the state it left behind, which is what the page then
 * shows; a client that flipped its own flag would be wrong after a re-read.
 */
interface ReadingApi {
    @POST("api/books/{id}/finished")
    suspend fun finish(
        @Path("id") editionId: String,
    ): ReadingState

    /** Takes back the latest read only: a book read twice is still read. */
    @DELETE("api/books/{id}/finished")
    suspend fun unfinish(
        @Path("id") editionId: String,
    ): ReadingState

    @POST("api/books/{id}/dnf")
    suspend fun giveUp(
        @Path("id") editionId: String,
    ): GaveUp

    @DELETE("api/books/{id}/dnf")
    suspend fun resume(
        @Path("id") editionId: String,
    ): GaveUp

    @PUT("api/books/{id}/rating")
    suspend fun rate(
        @Path("id") editionId: String,
        @Body rating: RatingChange,
    ): MyRating
}

@Serializable
data class ReadingState(
    val finished: Boolean = false,
    @SerialName("finished_at") val finishedAt: String? = null,
    @SerialName("times_finished") val timesFinished: Int = 0,
)

@Serializable
data class GaveUp(
    @SerialName("did_not_finish") val didNotFinish: Boolean = false,
)

/** Null takes the rating away. Only the rating: the review is the web's to write. */
@Serializable
data class RatingChange(
    val rating: Double?,
)

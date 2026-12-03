package com.fabledsword.librarian.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import retrofit2.http.Body
import retrofit2.http.DELETE
import retrofit2.http.GET
import retrofit2.http.POST
import retrofit2.http.PUT
import retrofit2.http.Path

/** The one piece of running the library that fits a phone: a scan now. */
interface AccountApi {
    /** Admin only: scan every folder of a library now rather than at the next schedule. */
    @POST("api/libraries/{id}/scan")
    suspend fun scanLibrary(
        @Path("id") libraryId: String,
    )
}

/**
 * The reader's own Hardcover account: read the link, link it by a code entered
 * at Hardcover, or let it go. What is sent and read back is set on the web.
 */
interface HardcoverApi {
    @GET("api/account/hardcover")
    suspend fun hardcover(): HardcoverAccount

    /** Their reading goal, read live from Hardcover. */
    @GET("api/account/hardcover/goals")
    suspend fun goals(): HardcoverGoals

    @PUT("api/account/hardcover/sync")
    suspend fun setSending(
        @Body change: SendingChange,
    ): HardcoverAccount

    /** Starts linking by a code entered at Hardcover. */
    @POST("api/account/hardcover/device")
    suspend fun startLink(): DeviceGrant

    @POST("api/account/hardcover/device/poll")
    suspend fun pollLink(): DevicePoll

    @DELETE("api/account/hardcover/device")
    suspend fun cancelLink()

    @DELETE("api/account/hardcover")
    suspend fun unlink()
}

@Serializable
data class HardcoverAccount(
    val linked: Boolean = false,
    @SerialName("has_token") val hasToken: Boolean = false,
    val username: String = "",
    @SerialName("profile_url") val profileUrl: String = "",
    val state: String = "",
    val problem: String = "",
    @SerialName("oauth_available") val oauthAvailable: Boolean = false,
    /** Whether what they start, finish and give up on is sent to Hardcover. */
    @SerialName("send_status") val sendStatus: Boolean = false,
    /** A sign-in under way, when it was started and not finished. */
    val pending: DeviceGrant? = null,
)

@Serializable
data class DeviceGrant(
    @SerialName("user_code") val userCode: String,
    @SerialName("verification_uri") val verificationUri: String,
    @SerialName("verification_uri_complete") val verificationUriComplete: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
    @SerialName("interval_seconds") val intervalSeconds: Int = DEFAULT_POLL_SECONDS,
) {
    private companion object {
        const val DEFAULT_POLL_SECONDS = 5
    }
}

@Serializable
data class SendingChange(
    @SerialName("send_status") val sendStatus: Boolean,
)

@Serializable
data class HardcoverGoals(
    val goals: List<HardcoverGoal> = emptyList(),
    /** Why there are none to show, when that is not "they set none". */
    val unavailable: String = "",
)

/** A reading goal: [goal] books, pages or hours ([metric]), [progress] of the way. */
@Serializable
data class HardcoverGoal(
    val id: Int,
    val goal: Int = 0,
    val metric: String = "book",
    val progress: Double = 0.0,
    @SerialName("end_date") val endDate: String = "",
    val description: String = "",
)

/** pending, linked, denied or expired. */
@Serializable
data class DevicePoll(
    val state: String,
    val account: HardcoverAccount? = null,
    val pending: DeviceGrant? = null,
)

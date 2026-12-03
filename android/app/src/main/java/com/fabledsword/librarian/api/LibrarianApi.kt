package com.fabledsword.librarian.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import okhttp3.ResponseBody
import retrofit2.Response
import retrofit2.http.Body
import retrofit2.http.GET
import retrofit2.http.POST
import retrofit2.http.Streaming
import retrofit2.http.Url

/**
 * The server's API, as the app calls it.
 *
 * Calls taking a [Url] run before there is a signed-in server, against an
 * address the reader typed, and never carry a token. The rest are relative,
 * and go to the signed-in server with its token (see [httpClient]).
 */
interface LibrarianApi {
    /** `GET /api/auth/setup`: open to anyone, and only a Librarian answers it this way. */
    @GET
    suspend fun setupStatus(
        @Url url: String,
    ): SetupStatus

    @GET
    suspend fun version(
        @Url url: String,
    ): VersionInfo

    @POST
    suspend fun login(
        @Url url: String,
        @Body body: LoginRequest,
    ): LoginResponse

    @GET("api/auth/me")
    suspend fun me(): User

    /** A Response rather than a body: the answer is a 204, and sign-out is best effort, so a refusal need not throw. */
    @POST("api/auth/logout")
    suspend fun logout(): Response<Unit>

    /** The Android app this server offers; 404 `no_client_apk` when it has none. */
    @GET("api/client/version")
    suspend fun clientVersion(): ClientVersion

    /** [url] is the server's own `apk_url`, a path on the signed-in server. */
    @Streaming
    @GET
    suspend fun download(
        @Url url: String,
    ): ResponseBody
}

/** `open` is required: a body without it is not a Librarian's. */
@Serializable
data class SetupStatus(
    val open: Boolean,
)

@Serializable
data class VersionInfo(
    val version: String,
)

@Serializable
data class LoginRequest(
    val username: String,
    val password: String,
    val remember: Boolean,
) {
    override fun toString() = "LoginRequest(username=$username)"
}

@Serializable
data class LoginResponse(
    val user: User,
    val token: String,
    @SerialName("expires_at") val expiresAt: String,
) {
    override fun toString() = "LoginResponse(user=$user, expiresAt=$expiresAt)"
}

@Serializable
data class User(
    val id: String,
    val username: String,
    @SerialName("display_name") val displayName: String = "",
    @SerialName("is_admin") val isAdmin: Boolean = false,
    @SerialName("manages_any") val managesAny: Boolean = false,
)

/**
 * The three version values are kept apart: [code] orders builds and
 * is what an update is decided on, [version] is the name a person reads, and
 * [channel] says which line it came from, absent when the server does not say.
 */
@Serializable
data class ClientVersion(
    val version: String,
    val code: Long,
    val channel: String? = null,
    @SerialName("apk_url") val apkUrl: String,
    @SerialName("size_bytes") val sizeBytes: Long,
    val sha256: String,
)

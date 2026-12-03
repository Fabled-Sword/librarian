package com.fabledsword.librarian.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import retrofit2.HttpException
import java.io.IOException

/** Why a call to the server gave no answer the app can use. */
sealed class ApiFailure(
    message: String,
    cause: Throwable? = null,
) : Exception(message, cause) {
    /**
     * The server answered with its error envelope. The message is the server's
     * own, written to be shown to the reader as it is; [code] is what the app
     * branches on, never the message.
     */
    class Server(
        val status: Int,
        val code: String,
        message: String,
        val fields: Map<String, String>,
        val requestId: String?,
    ) : ApiFailure(message)

    /** Nothing answered: a wrong address, a server that is down, or no network. */
    class Unreachable(
        cause: Throwable,
    ) : ApiFailure("Could not reach the server.", cause)

    /** Something answered with a body that is not what a Librarian sends. */
    class Unreadable(
        cause: Throwable,
    ) : ApiFailure("The server's answer could not be read.", cause)
}

/** The one JSON configuration for the wire. Fields the app does not know yet are ignored, not fatal. */
val wireJson = Json { ignoreUnknownKeys = true }

@Serializable
private data class Envelope(
    val error: Body? = null,
    @SerialName("request_id") val requestId: String? = null,
) {
    @Serializable
    data class Body(
        val code: String = "",
        val message: String = "",
        val fields: Map<String, String> = emptyMap(),
    )
}

/**
 * Reads an answer that was not a success. A body that is not the envelope (a
 * proxy's own error page, say) is still a failure, with words for the reader.
 */
fun serverFailure(
    status: Int,
    body: String?,
): ApiFailure.Server {
    val envelope = body?.let { runCatching { wireJson.decodeFromString<Envelope>(it) }.getOrNull() }
    val error = envelope?.error?.takeIf { it.code.isNotEmpty() }
    return if (error != null) {
        ApiFailure.Server(status, error.code, error.message, error.fields, envelope.requestId)
    } else {
        ApiFailure.Server(status, "http_$status", "The server answered $status.", emptyMap(), null)
    }
}

/** Runs one call, turning what Retrofit and OkHttp throw into an [ApiFailure]. */
suspend fun <T> apiCall(block: suspend () -> T): T = runCatching { block() }.getOrElse { throw asFailure(it) }

private fun asFailure(error: Throwable): Throwable =
    when (error) {
        is HttpException -> serverFailure(error.code(), error.response()?.errorBody()?.string())
        is IOException -> ApiFailure.Unreachable(error)
        is SerializationException -> ApiFailure.Unreadable(error)
        else -> error
    }

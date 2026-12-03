package com.fabledsword.librarian.offline

import com.fabledsword.librarian.api.PLACEHOLDER_BASE
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import java.io.IOException

/**
 * Sends what was written offline, in the order it was written, once the server
 * answers again. The server's own rules settle what wins: a place carries the
 * time it was read, and the server keeps the newest.
 *
 * A write the server refuses (4xx) is dropped, since sending it again would be
 * refused again. One it could not take (no answer, 5xx, or asked to be asked
 * again: [couldTakeLater]) stops the run, and it goes first next time
 * ([Resend] makes sure there is one).
 */
class Replay(
    private val client: OkHttpClient,
    private val outbox: Outbox,
) {
    private val running = Mutex()

    /** Writes are waiting for the server. */
    fun waiting(): Boolean = outbox.all().isNotEmpty()

    /** How many writes the server has now had. */
    suspend fun run(): Int =
        running.withLock {
            withContext(Dispatchers.IO) {
                var sent = 0
                var next = outbox.all().firstOrNull()
                while (next != null) {
                    val outcome = send(next)
                    if (outcome == Outcome.WAIT) break
                    outbox.sent(next)
                    if (outcome == Outcome.TAKEN) sent += 1
                    next = outbox.all().firstOrNull()
                }
                sent
            }
        }

    private enum class Outcome { TAKEN, REFUSED, WAIT }

    private fun send(pending: Pending): Outcome {
        val path = withServerIds(pending.path) ?: return Outcome.REFUSED
        val body =
            when {
                pending.body != null -> pending.body.toRequestBody(JSON)
                pending.method == "POST" || pending.method == "PUT" -> "".toRequestBody(JSON)
                else -> null
            }
        val request =
            Request
                .Builder()
                .url(PLACEHOLDER_BASE.trimEnd('/') + path)
                .method(pending.method, body)
                .build()
        return try {
            client.newCall(request).execute().use { response -> outcomeOf(pending, response) }
        } catch (ignored: IOException) {
            Outcome.WAIT
        }
    }

    private fun outcomeOf(
        pending: Pending,
        response: Response,
    ): Outcome =
        when {
            response.isSuccessful -> {
                val made = pending.madeAs
                val serverId = if (made != null) idIn(response.body?.string()) else null
                if (made != null && serverId != null) outbox.named(made, serverId)
                Outcome.TAKEN
            }
            response.code in CLIENT_ERRORS && !couldTakeLater(response.code) -> Outcome.REFUSED
            else -> Outcome.WAIT
        }

    /**
     * The path with any id this phone made swapped for the server's. Null
     * when it names something made offline that the server never took, so
     * there is nothing there to change.
     */
    private fun withServerIds(path: String): String? {
        val parts = path.split('/')
        val swapped = parts.map { part -> if (part.startsWith(MADE_PREFIX)) outbox.serverIdOf(part) else part }
        return if (swapped.any { it == null }) null else swapped.joinToString("/")
    }

    private fun idIn(text: String?): String? =
        text?.let { (parsed(it) as? JsonObject)?.get("id")?.jsonPrimitive?.contentOrNull }

    private companion object {
        val JSON = "application/json".toMediaType()
        val CLIENT_ERRORS = 400..499
        const val MADE_PREFIX = "offline-"
    }
}

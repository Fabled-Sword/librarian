package com.fabledsword.librarian.reader

import com.fabledsword.librarian.api.PLACEHOLDER_BASE
import com.fabledsword.librarian.offline.OfflineAnswers
import com.fabledsword.librarian.offline.couldTakeLater
import com.fabledsword.librarian.offline.parsed
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.IOException
import java.io.InputStream

/** The bridge's version this host speaks (docs/reader-bridge.md). */
const val BRIDGE_VERSION = 1

/** Sent on the page's window, with the port. */
const val CONNECT = "fl-reader:connect"

/** What the reader said, read from its JSON; null for anything that is not a message. */
fun readerMessage(text: String): JsonObject? = parsed(text) as? JsonObject

fun JsonObject.type(): String? = this["type"]?.jsonPrimitive?.content

/** [curl] is whether this host curls the page; it can draw one, so it always says. */
fun connectMessage(curl: Boolean): String =
    buildJsonObject {
        put("type", CONNECT)
        put("version", BRIDGE_VERSION)
        put("curl", curl)
    }.toString()

/**
 * The channels offered to the page until it takes one (docs/reader-bridge.md,
 * step 4). The page listens only once its scripts have run, after the load
 * event a WebView reports, so one `connect` posted then can go unheard and the
 * page waits for a host that already spoke. Each offer is a fresh channel; the
 * one the reader answers `ready` on is kept and the rest are closed.
 */
class Offers<P : Any>(
    private val limit: Int,
    private val close: (P) -> Unit,
) {
    private val open = mutableListOf<P>()
    private var made = 0

    var taken: P? = null
        private set

    /** Another offer is due: none taken yet, and the limit not reached. */
    fun due(): Boolean = taken == null && made < limit

    fun offered(port: P) {
        made++
        open += port
    }

    /** The reader answered on [port]. True the first time, when it becomes the one kept. */
    fun take(port: P): Boolean {
        if (taken != null || open.none { it === port }) return false
        taken = port
        open.filter { it !== port }.forEach(close)
        open.clear()
        return true
    }

    fun closeAll() {
        open.forEach(close)
        open.clear()
        taken?.let(close)
        taken = null
    }
}

fun turnMessage(
    dir: Int,
    animate: Boolean,
): String =
    buildJsonObject {
        put("type", "turn")
        put("dir", dir)
        put("animate", animate)
    }.toString()

/**
 * A file the page asked for itself, answered by the app: what a WebView needs
 * to hand it over. [body] is open, and the WebView closes it.
 */
class Fetched(
    val status: Int,
    val reason: String,
    val mime: String,
    val headers: Map<String, String>,
    val body: InputStream,
)

/**
 * The part of [url] after [server] when it is the server's API, which the
 * page reaches for itself only for a book's file (`stream_url`); null for
 * anything else, which the WebView loads as it would.
 */
fun apiPathOf(
    url: String,
    server: String,
): String? = url.removePrefix(server.trimEnd('/')).takeIf { it != url && it.startsWith("/api/") }

/**
 * The host's half of the bridge's requests: each one the reader would have
 * sent the server is sent through the app's signed-in client, and the server's
 * answer goes back as it came, error envelope and all. No answer is status 0.
 */
class ReaderHost(
    private val client: OkHttpClient,
    private val offline: OfflineAnswers? = null,
) {
    suspend fun answer(request: JsonObject): String {
        val id = request["id"]?.jsonPrimitive?.intOrNull ?: return ""
        val method = request["method"]?.jsonPrimitive?.content ?: "GET"
        val path = request["path"]?.jsonPrimitive?.content.orEmpty()
        val body = request["body"]
        val (status, answer) =
            if (!path.startsWith("/api/")) {
                // The reader asks the server's API and nothing else.
                FORBIDDEN to null
            } else {
                withContext(Dispatchers.IO) { answered(method, path, body) }
            }
        return buildJsonObject {
            put("type", "response")
            put("id", id)
            put("status", status)
            if (answer != null) put("body", answer)
        }.toString()
    }

    /**
     * A GET the page made of the API itself, with no token of its own: the
     * book's file. Sent through the signed-in client, Range and all, since
     * PDF.js reads a file in pieces. Null when nothing answered.
     */
    fun fetch(
        path: String,
        range: String?,
    ): Fetched? {
        val request =
            Request
                .Builder()
                .url(PLACEHOLDER_BASE.trimEnd('/') + path)
                .apply { range?.let { header("Range", it) } }
                .build()
        return try {
            val response = client.newCall(request).execute()
            val body = response.body ?: return null.also { response.close() }
            val mime = body.contentType()?.let { "${it.type}/${it.subtype}" } ?: "application/octet-stream"
            Fetched(
                status = response.code,
                reason = response.message.ifBlank { "OK" },
                mime = mime,
                headers = PASSED_ON.mapNotNull { name -> response.header(name)?.let { name to it } }.toMap(),
                body = body.byteStream(),
            )
        } catch (ignored: IOException) {
            null
        }
    }

    /**
     * The server's answer; with no server, the phone's ([OfflineAnswers]).
     * A kept book's answers follow what the server says, so it opens offline
     * as it was last seen.
     */
    private fun answered(
        method: String,
        path: String,
        body: JsonElement?,
    ): Pair<Int, JsonElement?> {
        val (status, text) = send(method, path, body)
        // No server, or a write it could not take now: the phone answers, and
        // a write it can stand in for is kept and sent until it is taken.
        val later = status == NO_ANSWER || (method != "GET" && couldTakeLater(status))
        val kept = if (later) offline?.answer(method, path, body) else null
        if (kept != null && (status == NO_ANSWER || kept.status != OfflineAnswers.NONE)) {
            return kept.status to kept.body
        }
        val answer = text?.let(::parsed)
        when {
            status !in SUCCESS || offline == null -> Unit
            method == "GET" && text != null -> offline.read(path, text)
            method != "GET" -> offline.wrote(method, path, body, answer)
        }
        return status to answer
    }

    private fun send(
        method: String,
        path: String,
        body: JsonElement?,
    ): Pair<Int, String?> {
        val payload =
            when {
                body != null -> body.toString().toRequestBody(JSON)
                method == "POST" || method == "PUT" -> "".toRequestBody(JSON)
                else -> null
            }
        val request =
            Request
                .Builder()
                .url(PLACEHOLDER_BASE.trimEnd('/') + path)
                .method(method, payload)
                .build()
        return try {
            client.newCall(request).execute().use { response ->
                response.code to response.body?.string()?.takeIf { it.isNotBlank() }
            }
        } catch (ignored: IOException) {
            NO_ANSWER to null
        }
    }

    private companion object {
        val JSON = "application/json".toMediaType()
        const val NO_ANSWER = 0
        const val FORBIDDEN = 403
        val SUCCESS = 200..299

        // What a ranged read needs to see of the server's answer.
        val PASSED_ON = listOf("Content-Length", "Content-Range", "Accept-Ranges")
    }
}

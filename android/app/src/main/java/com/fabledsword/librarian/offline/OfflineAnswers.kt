package com.fabledsword.librarian.offline

import com.fabledsword.librarian.offline.OfflineStore.Companion.LOOK_PATH
import com.fabledsword.librarian.offline.OfflineStore.Companion.POSITION
import com.fabledsword.librarian.offline.OfflineStore.Companion.booksPath
import com.fabledsword.librarian.offline.OfflineStore.Companion.editionOf
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonPrimitive
import java.time.Instant
import java.util.UUID

/** An answer as the bridge gives it: the HTTP status, and the JSON body if there is one. Status 0 is none. */
data class Answer(
    val status: Int,
    val body: JsonElement? = null,
)

/**
 * The server's part, played by the phone while it cannot be reached
 * (docs/reader-bridge.md, "A write made offline needs an answer the reader
 * can use"). Reads come from what was kept; writes about a kept book are
 * answered as the server would answer them, kept for replay, and applied to
 * the kept answers so the next read sees them.
 *
 * Online, [wrote] applies a write the server took to the kept answers the same
 * way, so a book read online and then opened offline opens where it was left.
 */
class OfflineAnswers(
    private val store: OfflineStore,
    private val outbox: Outbox,
    private val now: () -> Instant = Instant::now,
    private val newId: () -> String = { "offline-" + UUID.randomUUID() },
) {
    private val marks = KeptMarks(store, now, newId)

    fun answer(
        method: String,
        path: String,
        body: JsonElement?,
    ): Answer =
        when {
            // A place is worth keeping for any book, kept or streamed: the
            // network that went mid-chapter should not lose where it went.
            !store.covers(path) && !isPlace(method, path) -> Answer(NONE)
            method == "GET" -> store.answer(path)?.let { Answer(OK, parsed(it)) } ?: Answer(NONE)
            else -> offlineWrite(method, path, body)
        }

    /** Writes are waiting for the server. */
    fun waiting(): Boolean = outbox.all().isNotEmpty()

    private fun isPlace(
        method: String,
        path: String,
    ) = method == "PUT" && editionOf(path)?.let { path == booksPath(it) + POSITION } == true

    /** A write the server took, about a kept book: the kept answers follow it. */
    fun wrote(
        method: String,
        path: String,
        body: JsonElement?,
        answer: JsonElement?,
    ) {
        if (store.covers(path)) apply(method, path, body as? JsonObject, answer as? JsonObject)
    }

    /** A read the server answered, about a kept book: kept, for the next time there is no server. */
    fun read(
        path: String,
        answer: String,
    ) = store.remember(path, answer)

    private fun offlineWrite(
        method: String,
        path: String,
        body: JsonElement?,
    ): Answer {
        val sent = body as? JsonObject
        val made = if (method == "POST" && marks.isList(path)) newId() else null
        val answer = apply(method, path, sent, null, made) ?: return Answer(NONE)
        val at = sent?.get("at")?.jsonPrimitive?.contentOrNull ?: now().toString()
        outbox.queue(Pending(method, path, body?.toString(), at, madeAs = made))
        return answer
    }

    /**
     * One write applied to the kept answers. [served] is the server's own
     * answer when it took the write, and [made] the id for a thing made
     * offline. Null for a write this cannot stand in for.
     */
    private fun apply(
        method: String,
        path: String,
        sent: JsonObject?,
        served: JsonObject?,
        made: String? = null,
    ): Answer? {
        val edition = editionOf(path)
        val rest = edition?.let { path.removePrefix(booksPath(it)) }
        return when {
            path == LOOK_PATH && method == "PUT" -> look(sent, served)
            edition == null || rest == null -> null
            rest == POSITION && method == "PUT" -> place(path, sent)
            rest == FINISHED -> finished(edition, method == "POST", served)
            else -> marks.apply(method, path, sent, served, made)
        }
    }

    private fun look(
        sent: JsonObject?,
        served: JsonObject?,
    ): Answer {
        val look = served ?: sent ?: JsonObject(emptyMap())
        store.remember(LOOK_PATH, look.toString())
        return Answer(OK, look)
    }

    /** The place read: the kept position becomes it, with its own time. */
    private fun place(
        path: String,
        sent: JsonObject?,
    ): Answer {
        val old = store.answer(path)?.let(::parsed) as? JsonObject ?: JsonObject(emptyMap())
        val update = sent.orEmpty().filterKeys { it in PLACE_FIELDS }
        val at = sent?.get("at") ?: JsonPrimitive(now().toString())
        store.remember(path, JsonObject(old + update + ("updated_at" to at)).toString())
        return Answer(OK, JsonObject(emptyMap()))
    }

    private fun finished(
        edition: String,
        done: Boolean,
        served: JsonObject?,
    ): Answer {
        val path = booksPath(edition)
        val book = store.answer(path)?.let(::parsed) as? JsonObject ?: JsonObject(emptyMap())
        val times = book["times_finished"]?.jsonPrimitive?.intOrNull ?: 0
        val said =
            served ?: buildJsonObject {
                put("finished", JsonPrimitive(done))
                put("finished_at", if (done) JsonPrimitive(now().toString()) else JsonNull)
                put("times_finished", JsonPrimitive(if (done) times + 1 else maxOf(0, times - 1)))
            }
        val changed = book + said + if (done) mapOf("did_not_finish" to JsonPrimitive(false)) else emptyMap()
        store.remember(path, JsonObject(changed).toString())
        return Answer(OK, said)
    }

    companion object {
        const val NONE = 0
        const val OK = 200
        const val CREATED = 201
        const val NO_CONTENT = 204
        private const val FINISHED = "/finished"

        // What a place write says that a place read answers with.
        private val PLACE_FIELDS = setOf("kind", "value", "seconds", "progress_pct")
    }
}

/** JSON text read back; null for anything that is not JSON. */
internal fun parsed(text: String): JsonElement? =
    try {
        Json.parseToJsonElement(text)
    } catch (ignored: SerializationException) {
        null
    }

internal fun JsonObject?.orEmpty(): JsonObject = this ?: JsonObject(emptyMap())

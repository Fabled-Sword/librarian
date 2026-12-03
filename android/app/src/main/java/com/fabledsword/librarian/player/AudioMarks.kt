package com.fabledsword.librarian.player

import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.Bookmark
import com.fabledsword.librarian.api.BookmarkWrite
import com.fabledsword.librarian.api.Bookmarks
import com.fabledsword.librarian.api.PlaybackApi
import com.fabledsword.librarian.api.apiCall
import com.fabledsword.librarian.api.wireJson
import com.fabledsword.librarian.offline.OfflineAnswers
import com.fabledsword.librarian.offline.OfflineAnswers.Companion.NONE
import com.fabledsword.librarian.offline.couldTakeLater
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.JsonElement

/**
 * A listener's bookmarks in a recording, the same list the web's
 * reader keeps for an ebook: on the server, and for a kept book on the phone
 * too, so one marked with no network is there, and sent when there is one.
 * Each call answers the list as it now stands, in book order, or null when
 * neither the server nor the phone could say.
 */
class AudioMarks(
    private val api: PlaybackApi,
    private val offline: OfflineAnswers? = null,
    private val replay: (suspend () -> Unit)? = null,
) {
    suspend fun list(editionId: String): List<Bookmark>? {
        val path = path(editionId)
        return try {
            val marks = apiCall { api.bookmarks(editionId) }
            offline?.read(path, wireJson.encodeToString(Bookmarks.serializer(), marks))
            inOrder(marks.bookmarks)
        } catch (failure: ApiFailure) {
            if (kept(failure)) keptList(editionId) else null
        }
    }

    /** The place marked; [label] names it. Null when it was not marked. */
    suspend fun add(
        editionId: String,
        seconds: Double,
        label: String?,
        fraction: Double?,
    ): List<Bookmark>? {
        val write = BookmarkWrite(Bookmark.SECONDS, seconds, label, fraction)
        val body = wireJson.encodeToJsonElement(BookmarkWrite.serializer(), write)
        return written(editionId, "POST", path(editionId), body) {
            val made = api.addBookmark(editionId, write)
            wireJson.encodeToJsonElement(Bookmark.serializer(), made)
        }
    }

    suspend fun remove(
        editionId: String,
        markId: String,
    ): List<Bookmark>? =
        written(editionId, "DELETE", path(editionId) + "/" + markId, null) {
            api.removeBookmark(editionId, markId)
            null
        }

    /** A write sent; the server away, the phone takes it for a kept book and sends it later. */
    private suspend fun written(
        editionId: String,
        method: String,
        path: String,
        body: JsonElement?,
        send: suspend () -> JsonElement?,
    ): List<Bookmark>? {
        try {
            val answer = apiCall { send() }
            offline?.wrote(method, path, body, answer)
            if (offline?.waiting() == true) replay?.invoke()
        } catch (failure: ApiFailure) {
            // Asked again, the server would be away again: the phone's own list answers.
            val taken = kept(failure) && offline?.answer(method, path, body)?.status != NONE
            return if (taken) keptList(editionId) else null
        }
        return list(editionId)
    }

    private fun kept(failure: ApiFailure) = offline != null && couldTakeLater(failure)

    private fun keptList(editionId: String): List<Bookmark>? {
        val body = offline?.answer("GET", path(editionId), null)?.body ?: return null
        return decoded(body)?.bookmarks?.let(::inOrder)
    }

    private fun decoded(body: JsonElement): Bookmarks? =
        try {
            wireJson.decodeFromJsonElement(Bookmarks.serializer(), body)
        } catch (ignored: SerializationException) {
            null
        } catch (ignored: IllegalArgumentException) {
            null
        }

    private fun path(editionId: String) = "/api/books/$editionId/bookmarks"
}

/** A recording's own: a reader's ebook places left out, and in the order they come. */
fun inOrder(marks: List<Bookmark>): List<Bookmark> = marks.filter { it.at != null }.sortedBy { it.at }

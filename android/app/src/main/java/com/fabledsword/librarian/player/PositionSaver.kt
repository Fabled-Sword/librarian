package com.fabledsword.librarian.player

import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.PlaybackApi
import com.fabledsword.librarian.api.PositionWrite
import com.fabledsword.librarian.api.apiCall
import com.fabledsword.librarian.api.wireJson
import com.fabledsword.librarian.offline.OfflineAnswers
import com.fabledsword.librarian.offline.couldTakeLater
import java.time.Instant
import kotlin.math.abs

/**
 * Tells the server where the reader is, the way the web player does: on a
 * timer while playing and at whatever ends a stretch of it, and never the
 * same second twice. A write per position tick would be several a second.
 */
class PositionSaver(
    private val api: PlaybackApi,
    private val offline: OfflineAnswers? = null,
    private val replay: (suspend () -> Unit)? = null,
    private val now: () -> Instant = Instant::now,
) {
    private var book: String? = null
    private var saved = NOTHING
    private var savedStop = false

    /** True when the server took it; false when there was nothing new to say or it did not. */
    suspend fun save(
        editionId: String,
        seconds: Double,
        timeline: Timeline,
        stopped: Boolean = false,
    ): Boolean {
        if (editionId != book) {
            book = editionId
            saved = NOTHING
            savedStop = false
        }
        val moved = abs(seconds - saved) >= 1
        // Unmoved is still worth one send when it ends a stretch of listening:
        // the stop is what sends the reader's progress to Hardcover at once.
        if (!moved && !(stopped && !savedStop)) return false
        saved = seconds
        savedStop = stopped
        val write =
            PositionWrite(
                seconds = seconds,
                progressPct = timeline.percentAt(seconds),
                label = timeline.chapterAt(seconds)?.title?.takeIf { it.isNotBlank() },
                stopped = stopped,
                at = now().toString(),
            )
        val path = "/api/books/$editionId/position"
        val body = wireJson.encodeToJsonElement(PositionWrite.serializer(), write)
        return try {
            apiCall { api.setPosition(editionId, write) }
            offline?.wrote("PUT", path, body, null)
            // The server is back: anything written while it was away goes now.
            if (offline?.waiting() == true) replay?.invoke()
            true
        } catch (failure: ApiFailure) {
            // No server, or one that could not take it now: kept, with its
            // time, and sent until it is taken (offline/Resend.kt). Anything
            // else is refused for good; the next save tries afresh.
            if (offline != null && couldTakeLater(failure)) offline.answer("PUT", path, body) else forgetSaved()
            false
        }
    }

    private fun forgetSaved() {
        saved = NOTHING
        savedStop = false
    }

    private companion object {
        const val NOTHING = -1.0
    }
}

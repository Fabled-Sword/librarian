package com.fabledsword.librarian.offline

import android.content.Context
import android.net.ConnectivityManager
import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.CatalogueApi
import com.fabledsword.librarian.api.LibraryApi
import com.fabledsword.librarian.api.apiCall
import dagger.hilt.android.qualifiers.ApplicationContext
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import javax.inject.Inject
import javax.inject.Singleton

/**
 * The book the reader is on, kept on the phone without their pressing
 * Download. Whole books, kept automatically, so they are the first to go
 * when room is short ([roomFor]).
 *
 * - Playing a book, or opening it in the reader, keeps it, on any network.
 * - Near the end of a book, the next one in its series is kept too: on Wi-Fi
 *   only unless the reader chose Always, since nobody is streaming it yet.
 *
 * Each book is tried once a run; a try the server never answered is tried
 * again after [RETRY_MS], not on every tick of the player.
 */
@Singleton
class AutoKeep
    @Inject
    constructor(
        @ApplicationContext private val context: Context,
        private val downloads: Downloads,
        private val prefs: OfflinePrefs,
        private val catalogue: CatalogueApi,
        private val library: LibraryApi,
        private val store: OfflineStore,
    ) {
        private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        private val tried = Tries(RETRY_MS)
        private val ahead = Tries(RETRY_MS)

        /** Playing or reading [editionId]: kept whole, unless the reader turned keeping off. */
        fun opened(editionId: String) {
            if (prefs.keepMode() == KeepMode.Off || store.book(editionId) != null) return
            if (!tried.due(editionId)) return
            scope.launch { tried.done(editionId, downloads.keepAuto(editionId) !is KeepResult.Refused) }
        }

        /** [fraction] of the way through [editionId]: near the end, the next book of its series is fetched ahead. */
        fun listened(
            editionId: String,
            fraction: Double,
        ) {
            val mode = prefs.keepMode()
            val allowed = mode == KeepMode.Always || (mode == KeepMode.WifiOnly && !metered())
            if (fraction < NEAR_END || !allowed || !ahead.due(editionId)) return
            scope.launch { ahead.done(editionId, keepNext(editionId)) }
        }

        /** True when it is settled: kept, or there is no next book to keep. */
        private suspend fun keepNext(editionId: String): Boolean =
            try {
                val book = apiCall { catalogue.book(editionId) }
                val place = book.series.firstOrNull()
                val books = place?.let { apiCall { library.seriesBooks(it.id, book.format) }.items }.orEmpty()
                val next = place?.let { nextInSeries(it, editionId, books) }
                next == null || downloads.keepAuto(next.id) !is KeepResult.Refused
            } catch (ignored: ApiFailure) {
                false
            }

        private fun metered(): Boolean =
            context.getSystemService(ConnectivityManager::class.java)?.isActiveNetworkMetered ?: true

        private companion object {
            const val NEAR_END = 0.9
            const val RETRY_MS = 5 * 60 * 1000L
        }
    }

/**
 * Which books have been tried, and when one that did not settle may be tried
 * again: once settled, never again this run.
 */
class Tries(
    private val retryMs: Long,
    private val now: () -> Long = System::currentTimeMillis,
) {
    private val at = mutableMapOf<String, Long>()
    private val settled = mutableSetOf<String>()

    /** Whether [key] may be tried now; true marks it as being tried. */
    @Synchronized
    fun due(key: String): Boolean {
        val last = at[key]
        val ready = key !in settled && (last == null || now() - last >= retryMs)
        if (ready) at[key] = now()
        return ready
    }

    @Synchronized
    fun done(
        key: String,
        ok: Boolean,
    ) {
        if (ok) settled += key
    }
}

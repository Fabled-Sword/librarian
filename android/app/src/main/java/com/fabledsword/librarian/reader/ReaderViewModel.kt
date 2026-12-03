package com.fabledsword.librarian.reader

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.fabledsword.librarian.offline.AutoKeep
import com.fabledsword.librarian.offline.Downloads
import com.fabledsword.librarian.offline.OfflineAnswers
import com.fabledsword.librarian.offline.OfflineStore
import com.fabledsword.librarian.offline.PageFile
import com.fabledsword.librarian.offline.WebCopy
import com.fabledsword.librarian.session.Prefs
import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionState
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.OkHttpClient
import javax.inject.Inject

/**
 * Whether a turn draws the page curl: the reader's own choice, kept with their
 * other settings. On until they turn it off.
 */
class ReaderPrefs(
    private val prefs: Prefs,
) {
    fun curl(): Boolean = prefs.get(CURL) != "off"

    fun rememberCurl(on: Boolean) = prefs.put(mapOf(CURL to if (on) "on" else "off"))

    private companion object {
        const val CURL = "curl"
    }
}

data class ReaderUiState(
    val title: String = "",
    val problem: String? = null,
    val curl: Boolean = true,
    /** The reader's page may load: the phone's copy of it is current, or the server is away. */
    val ready: Boolean = false,
    /** The reader's own back button was pressed: the screen goes back. */
    val closed: Boolean = false,
)

@HiltViewModel
class ReaderViewModel
    @Inject
    constructor(
        client: OkHttpClient,
        offline: OfflineAnswers,
        private val downloads: Downloads,
        private val web: WebCopy,
        private val store: OfflineStore,
        private val session: Session,
        private val prefs: ReaderPrefs,
        private val autoKeep: AutoKeep,
    ) : ViewModel() {
        private val host = ReaderHost(client, offline)
        private val mutable = MutableStateFlow(ReaderUiState(curl = prefs.curl()))
        val state: StateFlow<ReaderUiState> = mutable.asStateFlow()

        init {
            viewModelScope.launch {
                // Long enough to hear which build the server runs; no longer,
                // since a server that is away can take its full timeout to say so.
                if (withTimeoutOrNull(CHECK_MS) { web.check().await() } == null) web.assumeUnreachable()
                mutable.update { it.copy(ready = true) }
            }
        }

        /** The page to load: the server's reader, hosted (`?embed`), as a fresh document. */
        fun pageFor(editionId: String): String? {
            store.opened(editionId)
            // Opened to read: kept on the phone, as a book being played is.
            autoKeep.opened(editionId)
            return server()?.let { "$it/books/$editionId/read?embed" }
        }

        /** The API path in a URL the page asked for itself, when it is this server's; null otherwise. */
        fun apiPath(url: String): String? = server()?.let { apiPathOf(url, it) }

        /**
         * The book's file, which the page fetches itself: from the phone when
         * it is kept whole, otherwise through the signed-in client. Off the main thread.
         */
        fun fetch(
            path: String,
            range: String?,
        ): Fetched? = downloads.cached(path, range) ?: host.fetch(path, range)

        /** One of the reader page's own files, from the phone's copy; null leaves it to the WebView. */
        fun pageFile(url: String): PageFile? {
            val server = server()?.trimEnd('/') ?: return null
            return url.removePrefix(server).takeIf { it != url && it.startsWith("/") }?.let(web::serve)
        }

        /** A message from the reader; [reply] posts the answer back on the port. */
        fun heard(
            message: JsonObject,
            reply: (String) -> Unit,
        ) {
            when (message.type()) {
                "request" -> viewModelScope.launch { reply(host.answer(message)) }
                "opened" -> mutable.update { it.copy(title = message["title"]?.jsonPrimitive?.content.orEmpty()) }
                "error" -> mutable.update { it.copy(problem = message["message"]?.jsonPrimitive?.content) }
                "curl" -> message["on"]?.jsonPrimitive?.booleanOrNull?.let(::setCurl)
                "close" -> mutable.update { it.copy(closed = true) }
                else -> Unit
            }
        }

        fun setCurl(on: Boolean) {
            prefs.rememberCurl(on)
            mutable.update { it.copy(curl = on) }
        }

        private fun server(): String? = (session.state.value as? SessionState.SignedIn)?.server

        private companion object {
            const val CHECK_MS = 3_000L
        }
    }

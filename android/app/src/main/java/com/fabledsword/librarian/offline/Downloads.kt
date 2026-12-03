package com.fabledsword.librarian.offline

import android.content.Context
import android.net.Uri
import androidx.annotation.OptIn
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DataSourceInputStream
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.cache.Cache
import androidx.media3.datasource.cache.CacheDataSource
import androidx.media3.datasource.cache.ContentMetadata
import androidx.media3.exoplayer.offline.Download
import androidx.media3.exoplayer.offline.DownloadManager
import androidx.media3.exoplayer.offline.DownloadRequest
import androidx.media3.exoplayer.offline.DownloadService
import com.fabledsword.librarian.api.BookDetail
import com.fabledsword.librarian.api.PLACEHOLDER_BASE
import com.fabledsword.librarian.api.Tracks
import com.fabledsword.librarian.api.wireJson
import com.fabledsword.librarian.player.NowPlaying
import com.fabledsword.librarian.reader.Fetched
import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionState
import dagger.hilt.android.qualifiers.ApplicationContext
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.IOException
import javax.inject.Inject
import javax.inject.Singleton

/** What came of asking to keep a book. */
sealed interface KeepResult {
    data object Started : KeepResult

    data class Refused(
        val why: String,
    ) : KeepResult

    /** Kept only once [going] go, or the allowance grows to [raiseToGb]: the reader's call. */
    data class NeedsRoom(
        val going: List<KeptBook>,
        val raiseToGb: Int?,
    ) : KeepResult
}

/** A stream address as the player and the downloads both name it, so a kept file is found by either. */
fun streamAddress(streamUrl: String): String = PLACEHOLDER_BASE.trimEnd('/') + streamUrl

/**
 * Whole books kept on the phone. A book is its files, in Media3's
 * download cache, plus the server's answers about it ([OfflineStore]), so the
 * player and the reader open it with no server. Space is the reader's to set,
 * and a book that would not fit makes room by letting finished books go
 * first, then the longest unopened.
 */
@Singleton
@OptIn(UnstableApi::class)
class Downloads
    @Inject
    constructor(
        @ApplicationContext private val context: Context,
        private val manager: DownloadManager,
        private val cache: Cache,
        private val store: OfflineStore,
        private val outbox: Outbox,
        private val client: OkHttpClient,
        private val prefs: OfflinePrefs,
        private val web: WebCopy,
        private val nowPlaying: NowPlaying,
        session: Session,
    ) {
        private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
        private val mutable = MutableStateFlow<Map<String, Keeping>>(emptyMap())
        private var ticking: Job? = null

        /** Each kept book's download, by edition. */
        val states: StateFlow<Map<String, Keeping>> = mutable.asStateFlow()
        val books: StateFlow<List<KeptBook>> = store.books

        init {
            manager.addListener(
                object : DownloadManager.Listener {
                    override fun onDownloadChanged(
                        downloadManager: DownloadManager,
                        download: Download,
                        finalException: Exception?,
                    ) = watch()

                    override fun onDownloadRemoved(
                        downloadManager: DownloadManager,
                        download: Download,
                    ) = watch()
                },
            )
            scope.launch {
                session.state.collect { state ->
                    if (state is SessionState.SignedIn && store.ownedBy("${state.server}|${state.username}")) {
                        // Another reader's books and unsent writes are not this one's.
                        outbox.clear()
                        DownloadService.sendRemoveAllDownloads(context, DownloadsService::class.java, false)
                    }
                }
            }
            watch()
        }

        fun usedBytes(): Long = store.books.value.sumOf { it.bytes }

        /**
         * Keeps [book] on the phone, as the reader's own download or, [auto],
         * because they are on it. A download of theirs that would push other
         * books out comes back as [KeepResult.NeedsRoom] for them to decide,
         * unless [makeRoom] says they have; an automatic one only ever pushes
         * out other automatic copies, and otherwise is not kept.
         */
        suspend fun keep(
            book: BookDetail,
            auto: Boolean = false,
            makeRoom: Boolean = false,
        ): KeepResult =
            withContext(Dispatchers.IO) {
                val already = store.book(book.id)
                when {
                    already != null && auto -> return@withContext KeepResult.Started
                    // Kept automatically and asked for now: theirs, with nothing to fetch again.
                    already?.auto == true && states.value[book.id] != Keeping.Failed -> {
                        store.claim(book.id)
                        return@withContext KeepResult.Started
                    }
                }
                val tracksText =
                    client.answerTo("/api/books/${book.id}/tracks")
                        ?: return@withContext KeepResult.Refused(UNREACHABLE)
                val tracks = tracksIn(tracksText) ?: return@withContext KeepResult.Refused(UNREADABLE)
                if (tracks.tracks.isEmpty()) {
                    return@withContext KeepResult.Refused(
                        "This book has no files to download.",
                    )
                }
                val files = tracks.tracks.map { KeptFile(it.id, it.streamUrl, it.sizeBytes) }
                val room =
                    roomFor(
                        others = store.books.value.filter { it.editionId != book.id },
                        need = files.sumOf { it.bytes },
                        capGb = prefs.capGb(),
                        finished = store::finished,
                        playing = setOfNotNull(nowPlaying.book.value?.editionId),
                        how = askingOf(auto, makeRoom),
                    )
                when (room) {
                    is Room.Refuse -> return@withContext KeepResult.Refused(room.why)
                    is Room.Ask -> return@withContext KeepResult.NeedsRoom(room.going, room.raiseToGb)
                    is Room.Make -> room.going.forEach(::forget)
                }
                val answers = answersFor(book) + (tracksPath(book.id) to tracksText)
                store.keep(
                    KeptBook(book.id, book.title, book.authors, book.format, book.coverUrl, files, auto = auto),
                    answers,
                )
                files.forEach { download(book.id, it) }
                // A kept ebook is read in the server's reader page, which must be here too.
                if (book.format != AUDIOBOOK) web.check()
                KeepResult.Started
            }

        /** Keeps a book the reader is on, by its edition, without asking them. */
        suspend fun keepAuto(editionId: String): KeepResult {
            if (store.book(editionId) != null) return KeepResult.Started
            val book = withContext(Dispatchers.IO) { client.answerTo(OfflineStore.booksPath(editionId))?.let(::bookIn) }
            return if (book == null) KeepResult.Refused(UNREACHABLE) else keep(book, auto = true)
        }

        private fun download(
            editionId: String,
            file: KeptFile,
        ) {
            val request =
                DownloadRequest
                    .Builder(fileId(editionId, file.id), Uri.parse(streamAddress(file.url)))
                    .setData(editionId.toByteArray())
                    .build()
            DownloadService.sendAddDownload(context, DownloadsService::class.java, request, false)
        }

        /** A book kept automatically becomes the reader's own: kept until they remove it. */
        fun claim(editionId: String) = store.claim(editionId)

        fun forget(editionId: String) {
            store.book(editionId)?.files?.forEach { file ->
                DownloadService.sendRemoveDownload(
                    context,
                    DownloadsService::class.java,
                    fileId(editionId, file.id),
                    false,
                )
            }
            store.forget(editionId)
            watch()
        }

        /**
         * A kept file the reader's page asked for, read from the cache, Range
         * and all. Null when it is not wholly here, which leaves it to the server.
         */
        fun cached(
            path: String,
            range: String?,
        ): Fetched? {
            val book = store.books.value.firstOrNull { kept -> kept.files.any { it.url == path } }
            val key = streamAddress(path)
            val length = wholeLength(key)
            if (book == null || length == null) return null
            val (from, to) = byteRange(range, length)
            val spec =
                DataSpec
                    .Builder()
                    .setUri(Uri.parse(key))
                    .setPosition(from)
                    .setLength(to - from + 1)
                    .build()
            val source = CacheDataSource.Factory().setCache(cache).createDataSource()
            val headers =
                buildMap {
                    put("Content-Length", (to - from + 1).toString())
                    put("Accept-Ranges", "bytes")
                    if (range != null) put("Content-Range", "bytes $from-$to/$length")
                }
            return Fetched(
                status = if (range != null) PARTIAL else OK,
                reason = if (range != null) "Partial Content" else "OK",
                mime = mimeFor(book.format),
                headers = headers,
                body = DataSourceInputStream(source, spec),
            )
        }

        /** How long a cached file is, when every byte of it is here. */
        private fun wholeLength(key: String): Long? =
            ContentMetadata
                .getContentLength(cache.getContentMetadata(key))
                .takeIf { it > 0 && cache.isCached(key, 0, it) }

        /** The server's answers a kept book needs offline, as it sent them. */
        private fun answersFor(book: BookDetail): Map<String, String> {
            val paths =
                listOf(OfflineStore.booksPath(book.id), OfflineStore.booksPath(book.id) + OfflineStore.POSITION) +
                    if (book.format == AUDIOBOOK) {
                        emptyList()
                    } else {
                        listOf("bookmarks", "highlights").map { "${OfflineStore.booksPath(book.id)}/$it" } +
                            OfflineStore.LOOK_PATH
                    }
            return paths.mapNotNull { path -> client.answerTo(path)?.let { path to it } }.toMap()
        }

        /** Reads where every download stands, each second while any is moving. */
        private fun watch() {
            if (ticking?.isActive == true) return
            ticking =
                scope.launch {
                    while (isActive) {
                        // The manager is the main thread's; its index is a database, read off it.
                        val live = manager.currentDownloads
                        val stored = withContext(Dispatchers.IO) { indexed() }
                        mutable.value =
                            keepingOf(
                                store.books.value,
                                (stored + live.associateBy { it.request.id }).values.map(::stateOf),
                            )
                        if (live.none {
                                it.state != Download.STATE_COMPLETED && it.state != Download.STATE_FAILED
                            }
                        ) {
                            break
                        }
                        delay(TICK_MS)
                    }
                }
        }

        /** Every download the manager has recorded, by id; the live ones carry fresher progress. */
        private fun indexed(): Map<String, Download> {
            val files = mutableMapOf<String, Download>()
            manager.downloadIndex.getDownloads().use { cursor ->
                while (cursor.moveToNext()) files[cursor.download.request.id] = cursor.download
            }
            return files
        }

        private companion object {
            const val AUDIOBOOK = "audiobook"
            const val TICK_MS = 1_000L
            const val OK = 200
            const val PARTIAL = 206
            const val UNREACHABLE = "Could not reach the server."
            const val UNREADABLE = "The server's answer could not be read."

            fun tracksPath(editionId: String) = OfflineStore.booksPath(editionId) + "/tracks"

            fun fileId(
                editionId: String,
                fileId: String,
            ) = "$editionId:$fileId"

            fun mimeFor(format: String): String =
                when (format) {
                    "epub" -> "application/epub+zip"
                    "pdf" -> "application/pdf"
                    else -> "application/octet-stream"
                }
        }
    }

/** The server's answer to a GET, as it sent it; null when it gave none worth keeping. */
private fun OkHttpClient.answerTo(path: String): String? =
    try {
        newCall(Request.Builder().url(PLACEHOLDER_BASE.trimEnd('/') + path).build())
            .execute()
            .use { if (it.isSuccessful) it.body?.string() else null }
    } catch (ignored: IOException) {
        null
    }

private fun stateOf(download: Download) =
    FileState(
        editionId = String(download.request.data),
        done = download.state == Download.STATE_COMPLETED,
        failed = download.state == Download.STATE_FAILED,
        bytes = download.bytesDownloaded,
    )

private fun askingOf(
    auto: Boolean,
    makeRoom: Boolean,
): Asking =
    when {
        auto -> Asking.Auto
        makeRoom -> Asking.Decided
        else -> Asking.Reader
    }

/** Whether the server last said this kept book is finished: those go first when room is short. */
private fun OfflineStore.finished(editionId: String): Boolean =
    answer(OfflineStore.booksPath(editionId))?.let { text ->
        (parsed(text) as? JsonObject)
            ?.get("finished")
            ?.jsonPrimitive
            ?.booleanOrNull
    } ?: false

private fun bookIn(text: String): BookDetail? =
    try {
        wireJson.decodeFromString<BookDetail>(text)
    } catch (ignored: SerializationException) {
        null
    }

private fun tracksIn(text: String): Tracks? =
    try {
        wireJson.decodeFromString<Tracks>(text)
    } catch (ignored: SerializationException) {
        null
    }

/**
 * The bytes a Range header asks for, within [length]: `bytes=a-b`, `bytes=a-`
 * or `bytes=-n`. The whole file when there is none or it cannot be read.
 */
fun byteRange(
    range: String?,
    length: Long,
): Pair<Long, Long> {
    val spec = range?.trim()?.takeIf { it.startsWith("bytes=") && ',' !in it }?.removePrefix("bytes=")
    val start = spec?.substringBefore('-')?.trim().orEmpty()
    val end = spec?.substringAfter('-')?.trim().orEmpty()
    val wanted =
        when {
            spec == null -> null
            start.isEmpty() -> end.toLongOrNull()?.let { (length - it).coerceAtLeast(0) to length - 1 }
            else -> start.toLongOrNull()?.let { it to (end.toLongOrNull() ?: (length - 1)).coerceAtMost(length - 1) }
        }
    return wanted?.takeIf { (a, b) -> a in 0..b } ?: (0L to length - 1)
}

package com.fabledsword.librarian.offline

import com.fabledsword.librarian.api.wireJson
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import java.io.File
import java.io.IOException
import java.time.Instant

/** One of a kept book's files: its id on the server, its stream address, and how big it is. */
@Serializable
data class KeptFile(
    val id: String,
    val url: String,
    val bytes: Long = 0,
)

/** A book kept on the phone: enough to list it, open it and play or read it with no server. */
@Serializable
data class KeptBook(
    @SerialName("edition_id") val editionId: String,
    val title: String,
    val authors: List<String> = emptyList(),
    val format: String = "",
    @SerialName("cover_url") val coverUrl: String? = null,
    val files: List<KeptFile> = emptyList(),
    @SerialName("kept_at") val keptAt: String = "",
    @SerialName("opened_at") val openedAt: String = "",
    /** Kept because the reader was on it, not because they asked: the first to go when room is short. */
    val auto: Boolean = false,
) {
    val bytes: Long get() = files.sumOf { it.bytes }
}

/**
 * A write the server has not had yet, as the app would have sent it.
 * [madeAs] is the id this phone gave a bookmark or highlight made offline,
 * mapped to the server's when the write is replayed.
 */
@Serializable
data class Pending(
    val method: String,
    val path: String,
    val body: String? = null,
    val at: String = "",
    @SerialName("made_as") val madeAs: String? = null,
)

@Serializable
private data class Kept(
    /** Whose these are: the server and the reader. Another's sign-in starts clean. */
    val owner: String = "",
    val books: List<KeptBook> = emptyList(),
    /** The server's answers to the reads a kept book needs, by API path, as it sent them. */
    val answers: Map<String, String> = emptyMap(),
)

/**
 * What the phone keeps to work without the server: the books and the server's
 * answers about them. The files themselves are in Media3's download cache
 * ([Downloads]); the writes waiting to be sent are the [Outbox]'s.
 */
class OfflineStore(
    file: File,
    private val now: () -> Instant = Instant::now,
) {
    private val disk = JsonFile(file, Kept.serializer()) { Kept() }
    private var kept: Kept = disk.load()
    private val listed = MutableStateFlow(kept.books)
    val books: StateFlow<List<KeptBook>> = listed.asStateFlow()

    @Synchronized
    fun book(editionId: String): KeptBook? = kept.books.firstOrNull { it.editionId == editionId }

    /** Signed in as [owner]: someone else's books and answers go. True when there were someone else's. */
    @Synchronized
    fun ownedBy(owner: String): Boolean {
        if (kept.owner == owner) return false
        val anyone = kept.owner.isNotEmpty()
        save(Kept(owner = owner))
        return anyone
    }

    @Synchronized
    fun keep(
        book: KeptBook,
        answers: Map<String, String>,
    ) {
        // A download the reader asked for stays theirs: keeping it again
        // because they are on it never turns it back into an automatic copy.
        val auto = book.auto && book(book.editionId)?.auto != false
        val stamped = book.copy(auto = auto, keptAt = now().toString(), openedAt = now().toString())
        val books = kept.books.filter { it.editionId != book.editionId } + stamped
        save(kept.copy(books = books, answers = kept.answers + answers))
    }

    /** The book goes, and what the server said about it; writes about it still wait to be sent. */
    @Synchronized
    fun forget(editionId: String) {
        val prefix = booksPath(editionId)
        save(
            kept.copy(
                books = kept.books.filter { it.editionId != editionId },
                answers = kept.answers.filterKeys { it != prefix && !it.startsWith("$prefix/") },
            ),
        )
    }

    /** Kept automatically until now; the reader's own from here on. */
    @Synchronized
    fun claim(editionId: String) {
        save(kept.copy(books = kept.books.map { if (it.editionId == editionId) it.copy(auto = false) else it }))
    }

    /** Opened just now, which keeps it from being the first to go when space runs short. */
    @Synchronized
    fun opened(editionId: String) {
        val stamp = now().toString()
        save(kept.copy(books = kept.books.map { if (it.editionId == editionId) it.copy(openedAt = stamp) else it }))
    }

    /** Whether an API path is about a kept book; the reader's look belongs to them all. */
    @Synchronized
    fun covers(path: String): Boolean = path == LOOK_PATH || editionOf(path)?.let { book(it) } != null

    @Synchronized
    fun answer(path: String): String? = kept.answers[path]

    @Synchronized
    fun remember(
        path: String,
        answer: String,
    ) {
        if (covers(path)) save(kept.copy(answers = kept.answers + (path to answer)))
    }

    /** Something made offline has the server's id now, and the kept answers say so. */
    @Synchronized
    fun renamed(
        madeAs: String,
        serverId: String,
    ) {
        val quoted = "\"$madeAs\""
        save(kept.copy(answers = kept.answers.mapValues { (_, text) -> text.replace(quoted, "\"$serverId\"") }))
    }

    private fun save(next: Kept) {
        kept = next
        listed.value = next.books
        disk.save(next)
    }

    companion object {
        const val LOOK_PATH = "/api/account/reader"
        const val POSITION = "/position"

        fun booksPath(editionId: String) = "/api/books/$editionId"

        /** The edition in `/api/books/{id}…`, or null for any other path. */
        fun editionOf(path: String): String? =
            path
                .removePrefix("/api/books/")
                .takeIf { it != path }
                ?.substringBefore('/')
                ?.substringBefore('?')
                ?.takeIf { it.isNotEmpty() }
    }
}

/**
 * One small JSON document on disk, written whole and swapped in, so a crash
 * mid-write leaves the last good one. Unreadable is empty: what was kept is a
 * convenience, and the server still has everything it took.
 */
class JsonFile<T>(
    private val file: File,
    private val serializer: KSerializer<T>,
    private val empty: () -> T,
) {
    fun load(): T =
        try {
            if (file.exists()) storeJson.decodeFromString(serializer, file.readText()) else empty()
        } catch (ignored: SerializationException) {
            empty()
        } catch (ignored: IOException) {
            empty()
        }

    fun save(value: T) {
        try {
            file.parentFile?.mkdirs()
            val written = File(file.path + ".new")
            written.writeText(storeJson.encodeToString(serializer, value))
            if (!written.renameTo(file)) written.copyTo(file, overwrite = true)
        } catch (ignored: IOException) {
            // Held in memory for this run; the next write tries the disk again.
        }
    }

    private companion object {
        val storeJson = Json(wireJson) { encodeDefaults = true }
    }
}

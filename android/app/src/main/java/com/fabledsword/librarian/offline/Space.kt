package com.fabledsword.librarian.offline

import com.fabledsword.librarian.api.Book
import com.fabledsword.librarian.api.SeriesPlace
import com.fabledsword.librarian.session.Prefs

/**
 * When the book the reader is on is kept without asking. Playing or opening a
 * book keeps it on any network but Off: streaming it on mobile data is already
 * their say-so. The mode decides what is fetched ahead of them, the next book
 * of a series.
 */
enum class KeepMode(
    val label: String,
) {
    Off("Off"),
    WifiOnly("On Wi-Fi only"),
    Always("Always"),
}

/** How much of the phone kept books may take, and when books are kept unasked: the reader's choice. */
class OfflinePrefs(
    private val prefs: Prefs,
) {
    fun capGb(): Int = prefs.get(CAP)?.toIntOrNull()?.takeIf { it in CAPS_GB } ?: DEFAULT_GB

    fun capBytes(): Long = capGb() * BYTES_PER_GB

    fun rememberCap(gb: Int) = prefs.put(mapOf(CAP to gb.toString()))

    fun keepMode(): KeepMode = KeepMode.entries.firstOrNull { it.name == prefs.get(MODE) } ?: KeepMode.WifiOnly

    fun rememberKeepMode(mode: KeepMode) = prefs.put(mapOf(MODE to mode.name))

    companion object {
        val CAPS_GB = listOf(1, 2, 5, 10, 20, 50)
        const val DEFAULT_GB = 5
        const val BYTES_PER_GB = 1_000_000_000L
        private const val CAP = "downloads_cap_gb"
        private const val MODE = "keep_mode"
    }
}

/** Where a kept book's download stands. */
sealed interface Keeping {
    data class Downloading(
        val fraction: Float,
    ) : Keeping

    data object Ready : Keeping

    data object Failed : Keeping
}

/** One downloaded file as Media3 reports it, reduced to what decides a book's state. */
data class FileState(
    val editionId: String,
    val done: Boolean,
    val failed: Boolean,
    val bytes: Long,
)

/** Each kept book's state from its files': ready when every one is down, failed when any failed. */
fun keepingOf(
    books: List<KeptBook>,
    files: List<FileState>,
): Map<String, Keeping> {
    val byBook = files.groupBy { it.editionId }
    return books.associate { book ->
        val mine = byBook[book.editionId].orEmpty()
        val state =
            when {
                mine.any { it.failed } -> Keeping.Failed
                mine.size >= book.files.size && mine.all { it.done } -> Keeping.Ready
                else -> Keeping.Downloading(fraction(mine.sumOf { it.bytes }, book.bytes))
            }
        book.editionId to state
    }
}

private fun fraction(
    done: Long,
    total: Long,
): Float = if (total <= 0) 0f else (done.toFloat() / total).coerceIn(0f, 1f)

/**
 * Which kept books go to make [need] bytes of room under [cap]: copies kept
 * automatically first, since they are what uses the cache, then finished books,
 * then the longest unopened, and never [spare] (the book being kept, the one
 * playing, and for an automatic keep every book the reader downloaded). Null
 * when even all of them would not make room.
 */
fun toMakeRoom(
    books: List<KeptBook>,
    finished: (String) -> Boolean,
    need: Long,
    cap: Long,
    spare: Set<String>,
): List<String>? {
    var over = books.sumOf { it.bytes } + need - cap
    if (over <= 0) return emptyList()
    val order =
        books
            .filter { it.editionId !in spare }
            .sortedWith(
                compareByDescending<KeptBook> { it.auto }
                    .thenByDescending { finished(it.editionId) }
                    .thenBy { it.openedAt },
            )
    val going = mutableListOf<String>()
    for (book in order) {
        if (over <= 0) break
        going += book.editionId
        over -= book.bytes
    }
    return going.takeIf { over <= 0 }
}

/** Who is asking for a book to be kept. */
enum class Asking {
    /** The reader is on it: it may push out only other automatic copies. */
    Auto,

    /** The reader's Download: anything it would push out is theirs to approve first. */
    Reader,

    /** The reader's Download, with what it pushes out approved. */
    Decided,
}

/** What keeping a book needs done first. */
sealed interface Room {
    /** Room is made by letting [going] go, none of them the reader's to approve. */
    data class Make(
        val going: List<String>,
    ) : Room

    /** The reader decides: let [going] go, or allow [raiseToGb] (when there is a size that fits). */
    data class Ask(
        val going: List<KeptBook>,
        val raiseToGb: Int?,
    ) : Room

    data class Refuse(
        val why: String,
    ) : Room
}

/**
 * Whether a book of [need] bytes can be kept beside [others] under [capGb],
 * and what that costs. The book [playing] is never let go; nor, for an
 * automatic keep, is any book the reader downloaded themselves.
 */
fun roomFor(
    others: List<KeptBook>,
    need: Long,
    capGb: Int,
    finished: (String) -> Boolean,
    playing: Set<String>,
    how: Asking,
): Room {
    val auto = how == Asking.Auto
    val spare = if (auto) playing + others.filterNot { it.auto }.map { it.editionId } else playing
    val going = toMakeRoom(others, finished, need, capGb * OfflinePrefs.BYTES_PER_GB, spare)
    val raise = raiseTo(others.sumOf { it.bytes }, need, capGb)
    return when {
        going == null && (auto || raise == null) ->
            Room.Refuse("This book needs ${sizeWords(need)}, more than the $capGb GB set aside for downloads can hold.")
        going == null -> Room.Ask(emptyList(), raise)
        going.isEmpty() || how != Asking.Reader -> Room.Make(going)
        else -> Room.Ask(others.filter { it.editionId in going }, raise)
    }
}

/**
 * The smallest allowance on offer that holds [used] bytes and [need] more, when
 * it is more than [capGb]: the "allow more space" a download that would push
 * books out offers. Null when none is bigger and big enough.
 */
fun raiseTo(
    used: Long,
    need: Long,
    capGb: Int,
): Int? = OfflinePrefs.CAPS_GB.firstOrNull { it > capGb && it * OfflinePrefs.BYTES_PER_GB >= used + need }

/**
 * The book after [here] in its series, among the series' [books] on the shelf:
 * the lowest position above this one's. Positions are the catalogue's words
 * ("2", "2.5", "3-4"), read by their leading number; a book without one is
 * never the next.
 */
fun nextInSeries(
    here: SeriesPlace,
    editionId: String,
    books: List<Book>,
): Book? {
    val at = leadingNumber(here.position) ?: return null
    return books
        .filter { it.id != editionId }
        .mapNotNull { book ->
            book.series
                .firstOrNull { it.id == here.id }
                ?.let { leadingNumber(it.position) }
                ?.takeIf { it > at }
                ?.let { book to it }
        }.minByOrNull { it.second }
        ?.first
}

private val LEADING_NUMBER = Regex("""^\s*(\d+(?:\.\d+)?)""")

private fun leadingNumber(position: String): Double? =
    LEADING_NUMBER
        .find(position)
        ?.groupValues
        ?.get(1)
        ?.toDoubleOrNull()

/** Bytes as a reader says them: "820 MB", "1.4 GB". */
fun sizeWords(bytes: Long): String =
    when {
        bytes >= OfflinePrefs.BYTES_PER_GB -> "%.1f GB".format(java.util.Locale.ROOT, bytes / GB)
        else -> "${(bytes / MB).toLong().coerceAtLeast(if (bytes > 0) 1 else 0)} MB"
    }

private const val GB = 1e9
private const val MB = 1e6

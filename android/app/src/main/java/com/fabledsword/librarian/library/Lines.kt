package com.fabledsword.librarian.library

import com.fabledsword.librarian.api.AuthorBook
import com.fabledsword.librarian.api.BookDetail
import com.fabledsword.librarian.ui.mediumLabel
import com.fabledsword.librarian.ui.runtime
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.DateTimeParseException
import java.time.format.FormatStyle
import java.util.Locale

/** "Audiobook · 12h 41m · 2021": what kind of copy this is, at a glance. */
fun facts(book: BookDetail): String =
    listOfNotNull(
        mediumLabel(book.format).takeIf { book.format.isNotEmpty() },
        runtime(book.runtimeSeconds).takeIf { it.isNotEmpty() },
        book.publishedYear?.toString(),
    ).joinToString(" · ")

/**
 * The series line under one of an author's books. The series itself is the
 * block's heading, so only the place in it and the year are said here.
 */
fun authorBookLine(book: AuthorBook): String =
    listOfNotNull(
        book.seriesPosition?.takeIf { book.series != null && it.isNotBlank() }?.let { "Book $it" },
        book.released?.take(YEAR_CHARS),
    ).joinToString(" · ")

private const val YEAR_CHARS = 4

/**
 * "Read on 6 September 2026", or how many times when it is more than once:
 * finishing is a history, and saying only "Read" throws away what it is for.
 */
fun readLine(
    book: BookDetail,
    zone: ZoneId = ZoneId.systemDefault(),
    locale: Locale = Locale.getDefault(),
): String {
    if (!book.finished) return ""
    val formatter = DateTimeFormatter.ofLocalizedDate(FormatStyle.LONG).withLocale(locale)
    val day =
        book.finishedAt?.let {
            try {
                Instant.parse(it).atZone(zone).format(formatter)
            } catch (ignored: DateTimeParseException) {
                null
            }
        }
    val times = book.timesFinished.coerceAtLeast(1)
    return when {
        times > 1 && day != null -> "Read $times times, most recently on $day."
        times > 1 -> "Read $times times."
        day != null -> "Read on $day."
        else -> "Read."
    }
}

/** A rating in words: "4½ stars", "1 star", "½ star". */
fun starWords(rating: Double): String {
    val whole = rating.toInt()
    val half = rating - whole >= HALF
    val said = (if (whole > 0) "$whole" else "") + (if (half) "½" else "")
    return "$said ${if (rating == 1.0 || rating == HALF) "star" else "stars"}"
}

/**
 * The rating after a tap on star [star]: that many stars, or half a star less
 * when it already shows that many, so half stars, which Hardcover takes, are
 * reachable with a finger.
 */
fun tapped(
    current: Double,
    star: Int,
): Double = if (current == star.toDouble()) star - HALF else star.toDouble()

private const val HALF = 0.5

/** One series' books inside a section, or the books in none, with [name] empty. */
data class SeriesBlock(
    val name: String,
    val books: List<AuthorBook>,
)

data class AuthorSection(
    val title: String,
    val blocks: List<SeriesBlock>,
) {
    val size: Int
        get() = blocks.sumOf { it.books.size }
}

/**
 * The web's author page: sections by medium, series blocks within them,
 * standalones last. A book is in every medium it is on the shelf in; one
 * whose medium nothing states still shows, under "Format not known".
 */
fun authorSections(books: List<AuthorBook>): List<AuthorSection> {
    val bySection =
        books
            .flatMap { book -> sectionsOf(book).map { it to book } }
            .groupBy({ it.first }, { it.second })
    return SECTIONS.mapNotNull { (key, title) ->
        bySection[key]?.let { AuthorSection(title, blocksOf(it)) }
    }
}

private val SECTIONS = listOf("audio" to "Audiobooks", "ebook" to "Books", "unknown" to "Format not known")

private fun sectionsOf(book: AuthorBook): List<String> {
    val out = mutableListOf<String>()
    if ("audiobook" in book.formats) out += "audio"
    if ("ebook" in book.formats) out += "ebook"
    return out.ifEmpty { listOf("unknown") }
}

/**
 * Grouped first, then drawn, so a standalone that follows a series can never
 * read as part of it. Keyed by name, as the web's is: a series with no id
 * still groups.
 */
private fun blocksOf(books: List<AuthorBook>): List<SeriesBlock> {
    val (inSeries, loose) = books.partition { !it.series.isNullOrBlank() }
    val blocks = inSeries.groupBy { it.series.orEmpty() }.map { (name, its) -> SeriesBlock(name, its) }
    return if (loose.isEmpty()) blocks else blocks + SeriesBlock("", loose)
}

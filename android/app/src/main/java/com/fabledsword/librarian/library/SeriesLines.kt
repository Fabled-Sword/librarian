package com.fabledsword.librarian.library

import com.fabledsword.librarian.api.SeriesCopy
import com.fabledsword.librarian.api.SeriesDetail
import com.fabledsword.librarian.api.SeriesVolume
import com.fabledsword.librarian.ui.count
import com.fabledsword.librarian.ui.mediumLabel
import kotlin.math.roundToInt

/**
 * The copy a place in a series opens on: the one the reader is part-way
 * through, else one in [format] (the medium they came from), else one they
 * finished, else the first.
 */
fun leadCopy(
    volume: SeriesVolume,
    format: String,
): SeriesCopy? =
    volume.copies.firstOrNull { it.state == "in_progress" }
        ?: volume.copies.firstOrNull { it.format == format }
        ?: volume.copies.firstOrNull { it.state == "finished" }
        ?: volume.copies.firstOrNull()

/** "3. The Warlord of Mars", or the title alone for a place the series gives no number. */
fun volumeTitle(volume: SeriesVolume): String =
    if (volume.position.isNotBlank()) "${volume.position}. ${volume.title}" else volume.title

/** "Audiobook · Ebook, omnibus of 2 · 40% through": the copies held, and where the reader is. */
fun volumeLine(
    volume: SeriesVolume,
    lead: SeriesCopy?,
): String {
    val copies =
        volume.copies.joinToString(" · ") {
            val medium = mediumLabel(it.format)
            if (it.holdsWorks > 1) "$medium, omnibus of ${it.holdsWorks}" else medium
        }
    val where =
        when {
            volume.finished -> "Finished"
            lead?.state == "in_progress" -> "${(lead.progress ?: 0.0).roundToInt()}% through"
            else -> ""
        }
    return listOf(copies, where).filter { it.isNotEmpty() }.joinToString(" · ")
}

/** What the series' one action says: start it, carry on with a book, or go on to the next. */
fun seriesVerb(series: SeriesDetail): String {
    val next = series.next ?: return ""
    return when {
        next.copies.any { it.state == "in_progress" } -> "Continue"
        series.volumes.any { it.finished } -> "Next"
        else -> "Start"
    }
}

/** "3 books", or "3 books · 2 not in your library" when the series has gaps. */
fun seriesCount(series: SeriesDetail): String {
    val books = count(series.books, "book")
    return if (series.gaps > 0) "$books · ${series.gaps} not in your library" else books
}

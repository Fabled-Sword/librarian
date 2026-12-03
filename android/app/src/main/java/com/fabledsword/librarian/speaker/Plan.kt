package com.fabledsword.librarian.speaker

import com.fabledsword.librarian.api.CastLinks
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

/**
 * One thing a speaker plays: a link, and where it sits in the book. A file
 * sent as it is plays in the book's own time; a rendered stretch plays at
 * the reader's speed, so a second of the speaker's is [rate] of the book's.
 */
data class Stretch(
    val url: String,
    val mime: String,
    /** Where in the book it starts. */
    val bookStart: Double,
    /** How much of the book it holds. */
    val bookSeconds: Double,
    /** How long the speaker takes to play it. */
    val playSeconds: Double,
) {
    val rate: Double get() = if (playSeconds > 0) bookSeconds / playSeconds else 1.0
}

/**
 * A book as a speaker plays it: its stretches in order, and the one
 * translation between book seconds and a stretch and a time into it.
 */
class Plan(
    val stretches: List<Stretch>,
) {
    /** The stretch [bookSeconds] falls in, and how far into it the speaker must seek. */
    fun placeOf(bookSeconds: Double): Pair<Int, Double> {
        if (stretches.isEmpty()) return 0 to 0.0
        val index = stretches.indexOfLast { it.bookStart <= bookSeconds + EPSILON }.coerceAtLeast(0)
        val s = stretches[index]
        val into = (bookSeconds - s.bookStart).coerceIn(0.0, s.bookSeconds)
        return index to into / s.rate
    }

    /** Where in the book the speaker is, [speakerSeconds] into stretch [index]. */
    fun bookSecondsAt(
        index: Int,
        speakerSeconds: Double,
    ): Double {
        val s = stretches.getOrNull(index) ?: return end
        return s.bookStart + (speakerSeconds * s.rate).coerceIn(0.0, s.bookSeconds)
    }

    /** The end of the book. */
    val end: Double
        get() = stretches.lastOrNull()?.let { it.bookStart + it.bookSeconds } ?: 0.0

    /**
     * The stretch a speaker says it is playing, by the link it was given. A
     * renderer may hand the link back re-escaped, and a link made earlier
     * carries another signature and expiry, so a link that is not the same
     * text is matched by its file, reader, speed and the stretch it asks for.
     */
    fun indexOf(trackUri: String): Int? {
        val exact = stretches.indexOfFirst { it.url == trackUri }
        val key = linkKey(trackUri.replace("&amp;", "&"))
        val index = if (exact >= 0 || key == null) exact else stretches.indexOfFirst { linkKey(it.url) == key }
        return index.takeIf { it >= 0 }
    }

    companion object {
        fun of(links: CastLinks): Plan =
            Plan(
                links.tracks.flatMap { track ->
                    track.parts.map { part ->
                        Stretch(
                            url = part.url,
                            mime = part.mime,
                            bookStart = track.startSeconds + part.from,
                            bookSeconds = part.seconds,
                            playSeconds = part.renderedSeconds.takeIf { it > 0 } ?: part.seconds,
                        )
                    }
                },
            )
    }
}

private fun linkKey(url: String): String? =
    url.toHttpUrlOrNull()?.let { link ->
        val part = KEY_PARAMS.joinToString("&") { "$it=${link.queryParameter(it).orEmpty()}" }
        "${link.encodedPath}?$part"
    }

/** What makes two links the same stretch: the reader, the speed, where in the file it starts. */
private val KEY_PARAMS = listOf("u", "s", "f")

private const val EPSILON = 0.001

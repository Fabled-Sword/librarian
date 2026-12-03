package com.fabledsword.librarian.player

import com.fabledsword.librarian.api.Chapter
import com.fabledsword.librarian.api.Track

/** Where a point on the book's timeline falls: which track, and how far into it. */
data class Place(
    val track: Int,
    val offsetSeconds: Double,
)

/**
 * A book's timeline: its tracks laid end to end, and its chapters across
 * them. Everything the reader sees is in book seconds; the player only knows
 * a track and an offset, and this is the one translation between the two.
 */
class Timeline(
    val tracks: List<Track>,
    val chapters: List<Chapter>,
) {
    val total: Double = tracks.lastOrNull()?.let { it.startSeconds + it.durationSeconds } ?: 0.0

    fun placeOf(seconds: Double): Place {
        if (tracks.isEmpty()) return Place(0, 0.0)
        val at = seconds.coerceIn(0.0, total)
        val index = tracks.indexOfLast { it.startSeconds <= at }.coerceAtLeast(0)
        return Place(index, at - tracks[index].startSeconds)
    }

    fun secondsOf(
        track: Int,
        offsetSeconds: Double,
    ): Double = (tracks.getOrNull(track)?.startSeconds ?: 0.0) + offsetSeconds

    /**
     * What is playing at [seconds], as a person reads it: "MP3 · 64 kbps". Of
     * the track, not the book, since one book can hold files of more than one
     * quality. Whatever the scan did not read is left out, and with neither
     * there is nothing to say.
     */
    fun qualityAt(seconds: Double): String? {
        val track = tracks.getOrNull(placeOf(seconds).track) ?: return null
        return listOfNotNull(
            track.codec.takeIf { it.isNotBlank() }?.uppercase(),
            track.bitrateKbps.takeIf { it > 0 }?.let { "$it kbps" },
        ).joinToString(" · ").ifEmpty { null }
    }

    fun chapterAt(seconds: Double): Chapter? = chapters.lastOrNull { it.startSeconds <= seconds + EPSILON }

    /** The web's progress_pct: a percentage. */
    fun percentAt(seconds: Double): Double = if (total > 0) (seconds / total * PERCENT).coerceIn(0.0, PERCENT) else 0.0

    /**
     * Where the previous-chapter press goes: the start of this chapter, or of
     * the one before when already within its first seconds, as every physical
     * transport does. With no chapters, a minute back.
     */
    fun previousChapter(seconds: Double): Double {
        val here = chapterAt(seconds)
        return when {
            chapters.isEmpty() -> (seconds - NO_CHAPTER_SKIP).coerceAtLeast(0.0)
            here != null && seconds - here.startSeconds > RESTART_WINDOW -> here.startSeconds
            else -> chapters.lastOrNull { it.startSeconds < (here?.startSeconds ?: 0.0) }?.startSeconds ?: 0.0
        }
    }

    /** The next chapter's start, or the end of the book after the last. */
    fun nextChapter(seconds: Double): Double {
        if (chapters.isEmpty()) return (seconds + NO_CHAPTER_SKIP).coerceAtMost(total)
        return chapters.firstOrNull { it.startSeconds > seconds + EPSILON }?.startSeconds ?: total
    }

    private companion object {
        const val PERCENT = 100.0
        const val EPSILON = 0.001
        const val RESTART_WINDOW = 3.0
        const val NO_CHAPTER_SKIP = 60.0
    }
}

/** Where to start from a saved position: a few seconds back, since nobody remembers the sentence they stopped on. */
fun resumeAt(saved: Double): Double = (saved - RESUME_REWIND).coerceAtLeast(0.0)

private const val RESUME_REWIND = 5.0

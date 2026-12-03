package com.fabledsword.librarian.player

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import javax.inject.Inject
import javax.inject.Singleton

/** When the player stops by itself. */
sealed interface Sleep {
    data object Off : Sleep

    /**
     * At [endsAtMs] on the elapsed-time clock, which a change of the wall
     * clock does not move. [lengthMs] is how long it was set for, which a
     * shake adds again.
     */
    data class At(
        val endsAtMs: Long,
        val lengthMs: Long = 0,
    ) : Sleep

    /** When the chapter that began at [chapterStart] gives way to the next. */
    data class EndOfChapter(
        val chapterStart: Double,
    ) : Sleep
}

/** Whether [sleep] has come, given the clock and where the book is. */
fun sleepDue(
    sleep: Sleep,
    nowMs: Long,
    chapterStart: Double?,
): Boolean =
    when (sleep) {
        Sleep.Off -> false
        is Sleep.At -> nowMs >= sleep.endsAtMs
        is Sleep.EndOfChapter -> chapterStart != null && chapterStart != sleep.chapterStart
    }

/** Minutes left, rounded up, for the player to show; null when it is not counting down. */
fun minutesLeft(
    sleep: Sleep,
    nowMs: Long,
): Int? {
    val at = sleep as? Sleep.At ?: return null
    val left = (at.endsAtMs - nowMs).coerceAtLeast(0)
    return ((left + MINUTE_MS - 1) / MINUTE_MS).toInt()
}

private const val MINUTE_MS = 60_000L

/**
 * How loud the book plays as sleep nears: whole until the last
 * [FADE_MS], then down to nothing as it comes, so the book is not cut off
 * mid-word. Squared, because a falling amplitude sounds steady when it falls
 * faster at first; a straight line sounds like nothing happening until the
 * last few seconds.
 *
 * [toChapterEndMs] is how long is left of the chapter at the speed it is
 * playing, for a timer set to the chapter's end; null when there is none.
 */
fun sleepVolume(
    sleep: Sleep,
    nowMs: Long,
    toChapterEndMs: Long?,
): Float {
    val left =
        when (sleep) {
            Sleep.Off -> null
            is Sleep.At -> sleep.endsAtMs - nowMs
            is Sleep.EndOfChapter -> toChapterEndMs
        }
    if (left == null || left >= FADE_MS) return 1f
    val share = left.coerceAtLeast(0).toFloat() / FADE_MS
    return share * share
}

/** A timer shaken: as long again from now. Anything else is left as it is. */
fun extended(
    sleep: Sleep,
    nowMs: Long,
): Sleep = if (sleep is Sleep.At && sleep.lengthMs > 0) Sleep.At(nowMs + sleep.lengthMs, sleep.lengthMs) else sleep

/** The last half minute before sleep. */
const val FADE_MS = 30_000L

/** Set by the player screen, kept by the service, which pauses when it comes. */
@Singleton
class SleepTimer
    @Inject
    constructor() {
        private val mutable = MutableStateFlow<Sleep>(Sleep.Off)
        val sleep: StateFlow<Sleep> = mutable.asStateFlow()

        fun set(sleep: Sleep) {
            mutable.value = sleep
        }
    }

package com.fabledsword.librarian.player

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import javax.inject.Inject
import javax.inject.Singleton

/**
 * How far the skip buttons go, back and on, in seconds. Two values
 * because the two presses are for different things: back is "say that again",
 * a sentence or two, and on is passing over something, which wants more.
 */
data class Skips(
    val back: Int = DEFAULT_SKIP,
    val forward: Int = DEFAULT_SKIP,
)

/** The lengths offered: the ones Media3 draws a numbered button for, and two longer. */
val SKIP_CHOICES = listOf(5, 10, 15, 30, 45, 60)

/** Thirty each way, as the player always skipped before either could be chosen. */
const val DEFAULT_SKIP = 30

/**
 * The skip lengths, set by the player screen and remembered. Every skip
 * follows them — the screen's buttons, the mini player's, and the session's,
 * which are the notification's, the headset's and the car's.
 */
@Singleton
class SkipLengths
    @Inject
    constructor(
        private val prefs: ListeningPrefs,
    ) {
        private val mutable = MutableStateFlow(prefs.skips())
        val skips: StateFlow<Skips> = mutable.asStateFlow()

        fun set(skips: Skips) {
            prefs.rememberSkips(skips)
            mutable.value = skips
        }
    }

package com.fabledsword.librarian.player

import kotlin.math.sqrt

/**
 * A shake of the phone, read from the accelerometer, as a sleep timer's way
 * to be told "not yet" in the dark. Two jolts past [THRESHOLD_G]
 * within [WINDOW_MS] are a shake; one is a phone put down hard. After a shake
 * it rests for [REST_MS], so one shake counts once however long the hand
 * goes on.
 */
class ShakeDetector {
    private var firstJoltMs = NONE
    private var restUntilMs = NONE

    /** One reading, in m/s² on each axis; true when it completes a shake. */
    fun sample(
        x: Float,
        y: Float,
        z: Float,
        atMs: Long,
    ): Boolean {
        val jolt = atMs >= restUntilMs && sqrt(x * x + y * y + z * z) / EARTH >= THRESHOLD_G
        val shaken =
            when {
                !jolt -> false
                // A jolt: the first of a pair, or the second if the first was recent.
                firstJoltMs == NONE || atMs - firstJoltMs > WINDOW_MS -> {
                    firstJoltMs = atMs
                    false
                }
                // The same jolt read twice in a row is not a second one.
                atMs - firstJoltMs < APART_MS -> false
                else -> {
                    firstJoltMs = NONE
                    restUntilMs = atMs + REST_MS
                    true
                }
            }
        return shaken
    }

    private companion object {
        const val NONE = Long.MIN_VALUE
        const val EARTH = 9.81f
        const val THRESHOLD_G = 2.5f
        const val WINDOW_MS = 800L
        const val APART_MS = 120L
        const val REST_MS = 2_000L
    }
}

package com.fabledsword.librarian.player

import com.fabledsword.librarian.session.Prefs

/** The reader's playback speed, skip-silence and skip lengths, kept across books and launches. */
class ListeningPrefs(
    private val prefs: Prefs,
) {
    fun speed(): Float = prefs.get(SPEED)?.toFloatOrNull()?.takeIf { it in SPEEDS_ALLOWED } ?: 1f

    fun rememberSpeed(speed: Float) = prefs.put(mapOf(SPEED to speed.toString()))

    fun skipSilence(): Boolean = prefs.get(SKIP_SILENCE) == true.toString()

    fun rememberSkipSilence(on: Boolean) = prefs.put(mapOf(SKIP_SILENCE to on.toString()))

    fun skips(): Skips = Skips(back = skip(SKIP_BACK), forward = skip(SKIP_FORWARD))

    fun rememberSkips(skips: Skips) =
        prefs.put(mapOf(SKIP_BACK to skips.back.toString(), SKIP_FORWARD to skips.forward.toString()))

    // Only a length the screen offers: a stored value from elsewhere reads as the default.
    private fun skip(key: String): Int = prefs.get(key)?.toIntOrNull()?.takeIf { it in SKIP_CHOICES } ?: DEFAULT_SKIP

    private companion object {
        const val SPEED = "speed"
        const val SKIP_SILENCE = "skip_silence"
        const val SKIP_BACK = "skip_back"
        const val SKIP_FORWARD = "skip_forward"

        // A corrupted value must not reach the player, which refuses it.
        val SPEEDS_ALLOWED = 0.5f..3f
    }
}

package com.fabledsword.librarian.player

import androidx.media3.common.Player
import org.junit.jupiter.api.Test
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class PauseStepBackTest {
    @Test
    fun `a pause a person asked for steps back, from any control and from the sleep timer`() {
        assertTrue(stepsBackOnPause(Player.PLAY_WHEN_READY_CHANGE_REASON_USER_REQUEST))
    }

    @Test
    fun `a pause forced by another app's sound or by headphones coming out steps back`() {
        assertTrue(stepsBackOnPause(Player.PLAY_WHEN_READY_CHANGE_REASON_AUDIO_FOCUS_LOSS))
        assertTrue(stepsBackOnPause(Player.PLAY_WHEN_READY_CHANGE_REASON_AUDIO_BECOMING_NOISY))
    }

    @Test
    fun `the book reaching its end does not step back`() {
        assertFalse(stepsBackOnPause(Player.PLAY_WHEN_READY_CHANGE_REASON_END_OF_MEDIA_ITEM))
    }
}

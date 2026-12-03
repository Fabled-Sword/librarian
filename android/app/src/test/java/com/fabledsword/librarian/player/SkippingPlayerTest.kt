package com.fabledsword.librarian.player

import androidx.media3.common.Player
import com.fabledsword.librarian.testing.MemoryPrefs
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class SkippingPlayerTest {
    private val thirty = Skips()

    @Test
    fun `next and previous skip thirty seconds, as the screen's buttons do, rather than change track`() {
        assertEquals(30.0, skipFor(Player.COMMAND_SEEK_TO_NEXT, thirty))
        assertEquals(30.0, skipFor(Player.COMMAND_SEEK_TO_NEXT_MEDIA_ITEM, thirty))
        assertEquals(30.0, skipFor(Player.COMMAND_SEEK_FORWARD, thirty))
        assertEquals(-30.0, skipFor(Player.COMMAND_SEEK_TO_PREVIOUS, thirty))
        assertEquals(-30.0, skipFor(Player.COMMAND_SEEK_TO_PREVIOUS_MEDIA_ITEM, thirty))
        assertEquals(-30.0, skipFor(Player.COMMAND_SEEK_BACK, thirty))
    }

    @Test
    fun `back and on go by the lengths chosen for each`() {
        val chosen = Skips(back = 10, forward = 45)
        assertEquals(-10.0, skipFor(Player.COMMAND_SEEK_BACK, chosen))
        assertEquals(-10.0, skipFor(Player.COMMAND_SEEK_TO_PREVIOUS, chosen))
        assertEquals(45.0, skipFor(Player.COMMAND_SEEK_FORWARD, chosen))
        assertEquals(45.0, skipFor(Player.COMMAND_SEEK_TO_NEXT, chosen))
    }

    @Test
    fun `a seek to a place, the app's own and a chapter's, goes where it was sent`() {
        assertNull(skipFor(Player.COMMAND_SEEK_TO_MEDIA_ITEM, thirty))
        assertNull(skipFor(Player.COMMAND_SEEK_IN_CURRENT_MEDIA_ITEM, thirty))
        assertNull(skipFor(Player.COMMAND_SEEK_TO_DEFAULT_POSITION, thirty))
    }

    @Test
    fun `the lengths are remembered, and one the screen does not offer reads as thirty`() {
        val store = MemoryPrefs()
        val prefs = ListeningPrefs(store)
        assertEquals(Skips(30, 30), prefs.skips())
        prefs.rememberSkips(Skips(back = 15, forward = 60))
        assertEquals(Skips(15, 60), ListeningPrefs(store).skips())

        store.put(mapOf("skip_back" to "7", "skip_forward" to "lots"))
        assertEquals(Skips(30, 30), prefs.skips())
    }
}

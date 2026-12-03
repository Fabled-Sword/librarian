package com.fabledsword.librarian.update

import com.fabledsword.librarian.api.ClientVersion
import com.fabledsword.librarian.testing.MemoryPrefs
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

// The library's snackbar tells of a build once, then again a day later until
// it is installed, and remembers across a restart.
class TellingTest {
    private val hour = 60L * 60 * 1000

    @Test
    fun `a build not told of yet is news at once`() {
        assertTrue(dueToSay(build = 9, toldBuild = 0, toldAt = 0, now = hour))
        assertTrue(dueToSay(build = 9, toldBuild = 8, toldAt = hour, now = hour))
    }

    @Test
    fun `the same build is not said again within the day, and is the day after`() {
        assertFalse(dueToSay(build = 9, toldBuild = 9, toldAt = hour, now = hour + 23 * hour))
        assertTrue(dueToSay(build = 9, toldBuild = 9, toldAt = hour, now = hour + SAY_AGAIN_AFTER_MS))
    }

    @Test
    fun `a clock set back says it rather than hiding it`() {
        assertTrue(dueToSay(build = 9, toldBuild = 9, toldAt = 10 * hour, now = hour))
    }

    @Test
    fun `a build already downloaded is said to be ready, to install`() {
        val offer = ClientVersion("2026.10.26.1100", 3_560_000, "dev", "/api/client/apk", 10, "ab")
        val here = News(offer, ready = true)
        val there = News(offer, ready = false)
        assertEquals("Version 2026.10.26.1100 of the app is downloaded and ready.", toldWords(here))
        assertEquals("Install", toldAction(here))
        assertEquals("Version 2026.10.26.1100 of the app is on your server.", toldWords(there))
        assertEquals("Update", toldAction(there))
    }

    @Test
    fun `what was told is kept, and read back by a fresh reader of the same store`() {
        val prefs = MemoryPrefs()
        UpdateTold(prefs).told(build = 3_558_190, at = 42)
        val again = UpdateTold(prefs)
        assertEquals(3_558_190L, again.build())
        assertEquals(42L, again.at())
        assertEquals(0L, UpdateTold(MemoryPrefs()).build())
    }
}

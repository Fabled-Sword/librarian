package com.fabledsword.librarian.player

import com.fabledsword.librarian.testing.MemoryPrefs
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class SleepTest {
    @Test
    fun `a timer comes at its time, and the end of a chapter when the next begins`() {
        assertFalse(sleepDue(Sleep.Off, 1_000, 0.0))
        assertFalse(sleepDue(Sleep.At(5_000), 4_999, 0.0))
        assertTrue(sleepDue(Sleep.At(5_000), 5_000, 0.0))
        assertFalse(sleepDue(Sleep.EndOfChapter(100.0), 0, 100.0))
        assertTrue(sleepDue(Sleep.EndOfChapter(100.0), 0, 900.0))
        assertFalse(sleepDue(Sleep.EndOfChapter(100.0), 0, null))
    }

    @Test
    fun `minutes left are rounded up, and only for a countdown`() {
        assertEquals(15, minutesLeft(Sleep.At(900_000), 0))
        assertEquals(1, minutesLeft(Sleep.At(900_000), 899_999))
        assertEquals(0, minutesLeft(Sleep.At(900_000), 999_999))
        assertNull(minutesLeft(Sleep.EndOfChapter(0.0), 0))
    }

    @Test
    fun `the speed is remembered, and a value the player would refuse is not used`() {
        val prefs = MemoryPrefs()
        val listening = ListeningPrefs(prefs)
        assertEquals(1f, listening.speed())
        listening.rememberSpeed(1.5f)
        assertEquals(1.5f, ListeningPrefs(prefs).speed())
        prefs.values["speed"] = "40"
        assertEquals(1f, listening.speed())
    }

    @Test
    fun `skip-silence is off until turned on, and then remembered`() {
        val prefs = MemoryPrefs()
        val skipping = SilenceSkipping(ListeningPrefs(prefs))
        assertFalse(skipping.on.value)
        skipping.set(true)
        assertTrue(skipping.on.value)
        assertTrue(SilenceSkipping(ListeningPrefs(prefs)).on.value)
        skipping.set(false)
        assertFalse(SilenceSkipping(ListeningPrefs(prefs)).on.value)
    }

    @Test
    fun `the sleep button says what is set without being opened`() {
        assertEquals("Sleep", sleepCaption(Sleep.Off, null))
        assertEquals("23 min", sleepCaption(Sleep.At(0), 23))
        assertEquals("Chapter end", sleepCaption(Sleep.EndOfChapter(12.0), null))
    }

    @Test
    fun `the book plays whole until the last half minute, then fades to nothing`() {
        val at = Sleep.At(100_000, 900_000)
        assertEquals(1f, sleepVolume(at, 0, null))
        assertEquals(1f, sleepVolume(at, 70_000, null))
        assertEquals(0.25f, sleepVolume(at, 85_000, null), 0.001f)
        assertEquals(0f, sleepVolume(at, 100_000, null))
        assertEquals(0f, sleepVolume(at, 120_000, null))
        // No timer, whatever the chapter: whole.
        assertEquals(1f, sleepVolume(Sleep.Off, 99_999, 1_000))
    }

    @Test
    fun `the end of a chapter fades by what is left of the chapter`() {
        val end = Sleep.EndOfChapter(100.0)
        assertEquals(1f, sleepVolume(end, 0, 60_000))
        assertEquals(0.25f, sleepVolume(end, 0, 15_000), 0.001f)
        assertEquals(1f, sleepVolume(end, 0, null))
    }

    @Test
    fun `a shake sets the timer as long again from now, and changes nothing else`() {
        assertEquals(Sleep.At(1_500_000, 900_000), extended(Sleep.At(620_000, 900_000), 600_000))
        // Set before the length was kept, or no timer at all: as it was.
        assertEquals(Sleep.At(5_000), extended(Sleep.At(5_000), 1_000))
        assertEquals(Sleep.EndOfChapter(12.0), extended(Sleep.EndOfChapter(12.0), 1_000))
        assertEquals(Sleep.Off, extended(Sleep.Off, 1_000))
    }
}

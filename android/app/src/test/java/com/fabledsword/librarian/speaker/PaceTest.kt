package com.fabledsword.librarian.speaker

import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class PaceTest {
    /** The times, from 0, at which a book playing throughout is saved, asked every [askMs] for [forMs]. */
    private fun savesWhilePlaying(
        askMs: Long,
        forMs: Long,
    ): List<Long> {
        val pace = Pace(0)
        return (askMs..forMs step askMs).filter { pace.save(it, playing = true, stopping = false) }
    }

    @Test
    fun `a speaker asked each second is saved every ten`() {
        assertEquals(listOf(10_000L, 20_000L, 30_000L), savesWhilePlaying(askMs = 1_000, forMs = 30_000))
    }

    @Test
    fun `a speaker slow to answer is still saved every ten seconds, not every ten asks`() {
        // Two and a half seconds an ask, as a Sonos takes: ten asks would be a save every 25 s.
        assertEquals(listOf(10_000L, 20_000L, 30_000L, 40_000L, 50_000L, 60_000L), savesWhilePlaying(2_500, 60_000))
    }

    @Test
    fun `stopping saves at once, and a paused book is not saved again on the clock`() {
        val pace = Pace(0)
        assertFalse(pace.save(3_000, playing = true, stopping = false))
        assertTrue(pace.save(4_000, playing = false, stopping = true))
        assertFalse(pace.save(60_000, playing = false, stopping = false))
        // Playing again long after, the first ask saves, and the ten seconds run from there.
        assertTrue(pace.save(61_000, playing = true, stopping = false))
        assertFalse(pace.save(70_999, playing = true, stopping = false))
        assertTrue(pace.save(71_000, playing = true, stopping = false))
    }

    @Test
    fun `five minutes without playing is idle, however few asks were answered`() {
        val pace = Pace(0)
        assertFalse(pace.idle(10_000, playing = true))
        assertFalse(pace.idle(309_999, playing = false))
        assertTrue(pace.idle(310_000, playing = false))
        // Playing again starts the five minutes over.
        assertFalse(pace.idle(320_000, playing = true))
        assertFalse(pace.idle(600_000, playing = false))
    }
}

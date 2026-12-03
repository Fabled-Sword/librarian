package com.fabledsword.librarian.ui

import org.junit.jupiter.api.Test
import kotlin.test.assertEquals

class FormatTest {
    // The same cases as the web's fileSize, which this mirrors.
    @Test
    fun `a size is said in the largest unit that keeps it small`() {
        assertEquals("8 MB", fileSize(8_382_922))
        assertEquals("30 MB", fileSize(31_457_280))
        assertEquals("1.5 GB", fileSize(1_610_612_736))
        assertEquals("2 kB", fileSize(2_048))
    }

    @Test
    fun `a runtime is hours and minutes, as the web says it`() {
        assertEquals("", runtime(null))
        assertEquals("", runtime(0))
        assertEquals("45m", runtime(2_700))
        assertEquals("12h 42m", runtime(45_691))
        assertEquals("1h 00m", runtime(3_570))
        assertEquals("16h 11m", runtime(58_253))
    }

    @Test
    fun `media, counts and lists read as words`() {
        assertEquals("Audiobooks", mediumLabel("audiobook", many = true))
        assertEquals("Ebook", mediumLabel("ebook"))
        assertEquals("1 book", count(1, "book"))
        assertEquals("3 copies", count(3, "copy", "copies"))
        assertEquals("", joinNames(emptyList()))
        assertEquals("Ann", joinNames(listOf("Ann")))
        assertEquals("Ann, Bo and Cy", joinNames(listOf("Ann", "Bo", "Cy")))
    }

    @Test
    fun `a cover is decoded at the largest power of two that still fills its tile`() {
        assertEquals(1, sampleSize(400, 480))
        assertEquals(2, sampleSize(1_000, 480))
        assertEquals(4, sampleSize(2_000, 480))
        assertEquals(1, sampleSize(2_000, 0))
    }

    // progress_pct is a percentage: 0.2 is 92 seconds into a 12-hour book, not a fifth of it.
    @Test
    fun `progress is a percentage, drawn as a fraction`() {
        assertEquals(0.002f, throughFraction(0.2), absoluteTolerance = 1e-6f)
        assertEquals(0.5f, throughFraction(50.0))
        assertEquals(1f, throughFraction(130.0))
    }

    @Test
    fun `a place in a book reads as a player's clock, and a speed as a multiple`() {
        assertEquals("0:00", clock(0.0))
        assertEquals("2:03", clock(123.9))
        assertEquals("1:02:03", clock(3_723.0))
        assertEquals("12:41:31", clock(45_691.0))
        assertEquals("1×", speedLabel(1f))
        assertEquals("1.75×", speedLabel(1.75f))
        assertEquals("0.8×", speedLabel(0.8f))
    }
}

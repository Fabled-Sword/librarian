package com.fabledsword.librarian.library

import com.fabledsword.librarian.api.SeriesPlace
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals

/** A collection at two places in one series is two links on its page, keyed apart. */
class SeriesPlaceKeyTest {
    @Test
    fun `two places in one series are keyed apart`() {
        val places = listOf(SeriesPlace("s1", "Barsoom", "1"), SeriesPlace("s1", "Barsoom", "2"))
        assertEquals(2, places.map(seriesPlaceKey).distinct().size)
    }
}

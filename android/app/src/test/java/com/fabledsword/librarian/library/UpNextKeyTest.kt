package com.fabledsword.librarian.library

import com.fabledsword.librarian.api.Ref
import com.fabledsword.librarian.api.UpNext
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals

/** One book next in two series is two Up next cards, and they must not share a key. */
class UpNextKeyTest {
    @Test
    fun `a book next in two series is keyed apart`() {
        val shelf =
            listOf(
                UpNext(series = Ref("s1", "Romans Nationaux"), position = "4", workId = "w1", title = "Waterloo"),
                UpNext(series = Ref("s2", "Romans Nationaux Set"), position = "4", workId = "w1", title = "Waterloo"),
            )
        assertEquals(2, shelf.map(upNextKey).distinct().size)
    }
}

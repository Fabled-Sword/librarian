package com.fabledsword.librarian.offline

import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class SpaceTest {
    private fun book(
        id: String,
        bytes: Long,
        opened: String,
    ) = KeptBook(id, id, files = listOf(KeptFile("f-$id", "/api/media/f-$id/stream", bytes)), openedAt = opened)

    @Test
    fun `room is made with finished books first, then the longest unopened, and never the one playing`() {
        val books =
            listOf(
                book("old", 300, "2026-09-01T00:00:00Z"),
                book("done", 300, "2026-10-01T00:00:00Z"),
                book("playing", 300, "2026-08-01T00:00:00Z"),
                book("new", 300, "2026-10-03T00:00:00Z"),
            )
        val finished = { id: String -> id == "done" }
        assertEquals(emptyList(), toMakeRoom(books, finished, need = 100, cap = 1_500, spare = setOf("playing")))
        assertEquals(listOf("done"), toMakeRoom(books, finished, need = 300, cap = 1_200, spare = setOf("playing")))
        assertEquals(
            listOf("done", "old"),
            toMakeRoom(books, finished, need = 600, cap = 1_200, spare = setOf("playing")),
        )
        assertNull(toMakeRoom(books, finished, need = 1_000, cap = 1_200, spare = setOf("playing")))
    }

    @Test
    fun `a book is ready when every file is down, failed when any failed, and otherwise how far along`() {
        val books =
            listOf(
                book("a", 100, ""),
                KeptBook("b", "b", files = listOf(KeptFile("1", "/1", 50), KeptFile("2", "/2", 50))),
            )
        val files =
            listOf(
                FileState("a", done = true, failed = false, bytes = 100),
                FileState("b", done = true, failed = false, bytes = 50),
            )
        assertEquals(mapOf("a" to Keeping.Ready, "b" to Keeping.Downloading(0.5f)), keepingOf(books, files))
        val failed = files + FileState("b", done = false, failed = true, bytes = 0)
        assertEquals(Keeping.Failed, keepingOf(books, failed)["b"])
    }

    @Test
    fun `a range is read as HTTP says, and one that cannot be read is the whole file`() {
        assertEquals(0L to 99L, byteRange(null, 100))
        assertEquals(10L to 19L, byteRange("bytes=10-19", 100))
        assertEquals(90L to 99L, byteRange("bytes=90-", 100))
        assertEquals(80L to 99L, byteRange("bytes=-20", 100))
        assertEquals(50L to 99L, byteRange("bytes=50-500", 100))
        assertEquals(0L to 99L, byteRange("bytes=0-1,5-6", 100))
        assertEquals(0L to 99L, byteRange("items=1-2", 100))
    }

    @Test
    fun `sizes are said as a reader says them`() {
        assertEquals("820 MB", sizeWords(820_000_000))
        assertEquals("1.4 GB", sizeWords(1_400_000_000))
        assertEquals("1 MB", sizeWords(1_000))
        assertEquals("0 MB", sizeWords(0))
    }
}

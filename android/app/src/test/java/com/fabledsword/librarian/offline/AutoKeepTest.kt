package com.fabledsword.librarian.offline

import com.fabledsword.librarian.api.Book
import com.fabledsword.librarian.api.SeriesPlace
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

class AutoKeepTest {
    private fun book(
        id: String,
        bytes: Long,
        opened: String = "",
        auto: Boolean = false,
    ) = KeptBook(
        id,
        id,
        files = listOf(KeptFile("f-$id", "/api/media/f-$id/stream", bytes)),
        openedAt = opened,
        auto = auto,
    )

    private val gb = OfflinePrefs.BYTES_PER_GB
    private val unfinished = { _: String -> false }

    @Test
    fun `automatic copies go before anything the reader downloaded, finished or not`() {
        val books =
            listOf(
                book("mine-done", gb, "2026-09-01T00:00:00Z"),
                book("auto-new", gb, "2026-10-03T00:00:00Z", auto = true),
            )
        val finished = { id: String -> id == "mine-done" }
        assertEquals(listOf("auto-new"), toMakeRoom(books, finished, need = gb, cap = 2 * gb, spare = emptySet()))
    }

    @Test
    fun `an automatic keep pushes out only other automatic copies, never a download or the book playing`() {
        val others =
            listOf(
                book("mine", 2 * gb),
                book("auto-old", gb, "2026-09-01T00:00:00Z", auto = true),
                book("playing", gb, "2026-08-01T00:00:00Z", auto = true),
            )
        val made = roomFor(others, need = gb, capGb = 4, unfinished, setOf("playing"), Asking.Auto)
        assertEquals(Room.Make(listOf("auto-old")), made)
        // Only the reader's own download or the book playing could make room: not kept.
        assertIs<Room.Refuse>(roomFor(others, need = 2 * gb, capGb = 4, unfinished, setOf("playing"), Asking.Auto))
    }

    @Test
    fun `a download of theirs that would push books out asks, naming them, with more room as the other way`() {
        val others = listOf(book("mine", 2 * gb, "2026-09-01T00:00:00Z"), book("auto", 2 * gb, auto = true))
        val asked = roomFor(others, need = 2 * gb, capGb = 5, unfinished, emptySet(), Asking.Reader)
        assertEquals(Room.Ask(listOf(others[1]), raiseToGb = 10), asked)
        // Approved: room is made, the automatic copy first.
        assertEquals(Room.Make(listOf("auto")), roomFor(others, 2 * gb, 5, unfinished, emptySet(), Asking.Decided))
        // Room to spare: nothing to ask.
        assertEquals(Room.Make(emptyList()), roomFor(others, gb, 5, unfinished, emptySet(), Asking.Reader))
    }

    @Test
    fun `a book bigger than every book together offers only more room, and past the largest size it is refused`() {
        val others = listOf(book("playing", 4 * gb))
        assertEquals(
            Room.Ask(emptyList(), raiseToGb = 10),
            roomFor(others, 3 * gb, 5, unfinished, setOf("playing"), Asking.Reader),
        )
        assertIs<Room.Refuse>(roomFor(others, 60 * gb, 5, unfinished, setOf("playing"), Asking.Reader))
    }

    @Test
    fun `more room is the smallest size on offer that holds it all`() {
        assertEquals(10, raiseTo(used = 4 * gb, need = 3 * gb, capGb = 5))
        assertEquals(20, raiseTo(used = 9 * gb, need = 3 * gb, capGb = 10))
        assertNull(raiseTo(used = 40 * gb, need = 20 * gb, capGb = 50))
    }

    @Test
    fun `the next in a series is the lowest position above this one, read by its leading number`() {
        val here = SeriesPlace("s", "Tarzan", "2")

        fun at(
            id: String,
            position: String,
        ) = Book(id, id, series = listOf(SeriesPlace("s", "Tarzan", position)))
        val books = listOf(at("one", "1"), at("two", "2"), at("four", "4"), at("three", "3 (Part 1)"), at("odd", "2.5"))
        assertEquals("odd", nextInSeries(here, "two", books)?.id)
        assertEquals("three", nextInSeries(SeriesPlace("s", "", "2.5"), "odd", books)?.id)
        assertNull(nextInSeries(SeriesPlace("s", "", "4"), "four", books))
        assertNull(nextInSeries(SeriesPlace("s", "", ""), "x", books))
    }

    @Test
    fun `a try is not repeated once it settles, and one the server never answered waits before the next`() {
        var now = 0L
        val tries = Tries(retryMs = 1_000, now = { now })
        assertTrue(tries.due("a"))
        assertFalse(tries.due("a"))
        tries.done("a", ok = false)
        now = 1_000
        assertTrue(tries.due("a"))
        tries.done("a", ok = true)
        now = 10_000
        assertFalse(tries.due("a"))
    }

    @Test
    fun `a download the reader asked for stays theirs when it is kept again because they are on it`(
        @TempDir dir: File,
    ) {
        val store = OfflineStore(File(dir, "offline.json"))
        store.keep(book("mine", gb), emptyMap())
        store.keep(book("mine", gb, auto = true), emptyMap())
        assertFalse(store.book("mine")!!.auto)

        store.keep(book("auto", gb, auto = true), emptyMap())
        assertTrue(store.book("auto")!!.auto)
        store.claim("auto")
        assertFalse(store.book("auto")!!.auto)
        // And it is still theirs after the store is read back.
        assertFalse(OfflineStore(File(dir, "offline.json")).book("auto")!!.auto)
    }
}

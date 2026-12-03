package com.fabledsword.librarian.library

import com.fabledsword.librarian.api.AuthorBook
import com.fabledsword.librarian.api.BookDetail
import com.fabledsword.librarian.api.Library
import org.junit.jupiter.api.Test
import java.time.ZoneOffset
import java.util.Locale
import kotlin.test.assertEquals
import kotlin.test.assertNull

class LinesTest {
    private fun book(
        id: String,
        series: String? = null,
        formats: List<String> = emptyList(),
    ) = AuthorBook(id = id, title = id, series = series, formats = formats)

    @Test
    fun `an author's books are sectioned by medium, then blocked by series with standalones last`() {
        val sections =
            authorSections(
                listOf(
                    book("martian", series = "The War of the Worlds", formats = listOf("audiobook", "ebook")),
                    // A standalone after a series must not read as part of it.
                    book("egg", formats = listOf("audiobook")),
                    book("kipps", series = "The War of the Worlds", formats = listOf("audiobook")),
                    book("chef", formats = listOf("ebook")),
                    book("unlisted"),
                ),
            )
        assertEquals(listOf("Audiobooks", "Books", "Format not known"), sections.map { it.title })
        val audio = sections.first()
        assertEquals(listOf("The War of the Worlds", ""), audio.blocks.map { it.name })
        assertEquals(listOf("martian", "kipps"), audio.blocks[0].books.map { it.id })
        assertEquals(listOf("egg"), audio.blocks[1].books.map { it.id })
        assertEquals(3, audio.size)
        // Held in both: in both.
        assertEquals(listOf("martian", "chef"), sections[1].blocks.flatMap { b -> b.books.map { it.id } })
    }

    @Test
    fun `a book held only as an ebook is under Books only`() {
        val aftermath =
            AuthorBook(
                id = "aftermath",
                title = "Aftermath",
                series = "The Lost Continent",
                formats = listOf("ebook"),
                editionId = "e16",
            )
        val sections = authorSections(listOf(aftermath))
        assertEquals(listOf("Books"), sections.map { it.title })
        assertEquals(listOf(aftermath), sections.single().blocks.flatMap { it.books })
    }

    @Test
    fun `an author's book line gives its place and its year`() {
        val book =
            AuthorBook(
                id = "b",
                title = "The Hound of the Baskervilles",
                series = "Sherlock Holmes",
                seriesPosition = "3",
                released = "2001-09-01",
            )
        assertEquals("Book 3 · 2001", authorBookLine(book))
        assertEquals("", authorBookLine(AuthorBook(id = "c", title = "c")))
    }

    @Test
    fun `a read book says when, and how many times once it is more than one`() {
        val read =
            BookDetail(id = "b", title = "b", finished = true, finishedAt = "2026-09-06T12:00:00Z", timesFinished = 1)
        assertEquals("Read on September 6, 2026.", readLine(read, ZoneOffset.UTC, Locale.US))
        assertEquals(
            "Read 3 times, most recently on September 6, 2026.",
            readLine(read.copy(timesFinished = 3), ZoneOffset.UTC, Locale.US),
        )
        assertEquals("Read.", readLine(read.copy(finishedAt = "not a date"), ZoneOffset.UTC, Locale.US))
        assertEquals("", readLine(read.copy(finished = false)))
    }

    @Test
    fun `stars are said as the web says them, and a second tap takes half a star off`() {
        assertEquals("4½ stars", starWords(4.5))
        assertEquals("1 star", starWords(1.0))
        assertEquals("½ star", starWords(0.5))
        assertEquals(4.0, tapped(0.0, 4))
        assertEquals(3.5, tapped(4.0, 4))
        assertEquals(4.0, tapped(3.5, 4))
    }

    @Test
    fun `the remembered library opens while it exists, otherwise the first`() {
        val audio = Library("a", "Audiobooks", "audiobook")
        val books = Library("b", "Books", "ebook")
        assertEquals(books, chooseLibrary(listOf(audio, books), "b"))
        assertEquals(audio, chooseLibrary(listOf(audio, books), "gone"))
        assertNull(chooseLibrary(emptyList(), "b"))
    }
}

package com.fabledsword.librarian.library

import com.fabledsword.librarian.api.Book
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals

/** A shelf starts a book without its page, as the web's BookCard does. */
class TileActionTest {
    private val started = mutableListOf<String>()
    private var toggled = 0
    private val starter = Starter(start = { started += it.id }, toggle = { toggled++ }, playing = "a1")

    @Test
    fun `an audiobook plays from its cover, and the one playing pauses`() {
        val other = tileAction(Book("a2", "The Monster Men", format = "audiobook"), starter)
        assertEquals("Play The Monster Men", other.label)
        assertEquals("play", other.glyph.name)
        other.onClick()
        assertEquals(listOf("a2"), started)

        val playing = tileAction(Book("a1", "The Outlaw of Torn", format = "audiobook"), starter)
        assertEquals("Pause The Outlaw of Torn", playing.label)
        assertEquals("pause", playing.glyph.name)
        playing.onClick()
        assertEquals(1, toggled)
        assertEquals(listOf("a2"), started)
    }

    @Test
    fun `anything else is read`() {
        val book = tileAction(Book("e1", "Barsoom", format = "ebook"), starter)
        assertEquals("Read Barsoom", book.label)
        assertEquals("read", book.glyph.name)
        book.onClick()
        assertEquals(listOf("e1"), started)
    }
}

package com.fabledsword.librarian.player

import com.fabledsword.librarian.api.Book
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class LibraryTreeTest {
    @Test
    fun `a browsed book names its edition, and nothing else is a book`() {
        assertEquals("e1", Node.bookOf("book/e1"))
        assertNull(Node.bookOf("book/"))
        assertNull(Node.bookOf(Node.CONTINUE))
        assertNull(Node.bookOf("library/l1"))
        // The app's own stream items are never read as a browsed book.
        assertNull(Node.bookOf("e1${ID_SEPARATOR}t1"))
    }

    @Test
    fun `a library is browsed by its first authors, A to Z, with nobody's books together at their own name`() {
        val books =
            listOf(
                Book(id = "1", title = "The Call of the Wild", authors = listOf("Jack London")),
                Book(id = "2", title = "The Monster Men", authors = listOf("Edgar Rice Burroughs", "Someone")),
                Book(id = "3", title = "The Sea-Wolf", authors = listOf("jack london")),
                Book(id = "4", title = "Anonymous"),
            )
        val grouped = byAuthor(books)
        assertEquals(listOf("Edgar Rice Burroughs", "Jack London", "Unknown author"), grouped.keys.toList())
        assertEquals(listOf("1", "3"), grouped.getValue("Jack London").map { it.id })
        assertEquals("author/l1/Jack London", Node.author("l1", "Jack London"))
    }
}

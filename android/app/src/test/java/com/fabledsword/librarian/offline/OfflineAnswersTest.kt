package com.fabledsword.librarian.offline

import com.fabledsword.librarian.testing.textAt
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.time.Instant
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

class OfflineAnswersTest {
    @TempDir
    lateinit var dir: File

    private val now = Instant.parse("2026-10-04T03:00:00Z")
    private var made = 0

    private fun parts(): Triple<OfflineStore, Outbox, OfflineAnswers> {
        val store = OfflineStore(File(dir, "offline.json")) { now }
        val outbox = Outbox(File(dir, "outbox.json"), store)
        val answers = OfflineAnswers(store, outbox, { now }, { "offline-${++made}" })
        store.keep(KeptBook("b1", "The Monster Men", files = listOf(KeptFile("f1", "/api/media/f1/stream", 10))), KEPT)
        return Triple(store, outbox, answers)
    }

    private fun body(text: String) = Json.parseToJsonElement(text)

    @Test
    fun `a kept book is read as the server last answered, and anything else has no answer`() {
        val (_, _, answers) = parts()
        val book = answers.answer("GET", "/api/books/b1", null)
        assertEquals(200, book.status)
        assertEquals("The Monster Men", book.body.textAt("title"))
        assertEquals(0, answers.answer("GET", "/api/books/b2", null).status)
        assertEquals(0, answers.answer("GET", "/api/books/b1/notes", null).status)
    }

    @Test
    fun `a place read offline is kept with its own time, and only the newest waits to be sent`() {
        val (store, outbox, answers) = parts()
        val first = """{"kind":"cfi","value":"epubcfi(/6/4)","progress_pct":10,"at":"2026-10-04T02:00:00Z"}"""
        val second = """{"kind":"cfi","value":"epubcfi(/6/8)","progress_pct":12,"at":"2026-10-04T02:05:00Z"}"""
        assertEquals(Answer(200, JsonObject(emptyMap())), answers.answer("PUT", "/api/books/b1/position", body(first)))
        answers.answer("PUT", "/api/books/b1/position", body(second))
        val kept = body(store.answer("/api/books/b1/position")!!).jsonObject
        assertEquals("epubcfi(/6/8)", kept.textAt("value"))
        assertEquals("2026-10-04T02:05:00Z", kept.textAt("updated_at"))
        assertEquals(listOf("2026-10-04T02:05:00Z"), outbox.all().map { it.at })

        // A streamed book's place is worth keeping too, though nothing else about it is.
        answers.answer("PUT", "/api/books/b9/position", body(first))
        assertEquals(2, outbox.all().size)
        assertNull(store.answer("/api/books/b9/position"))
    }

    @Test
    fun `a bookmark made offline is answered as the server would, listed, and can be taken back`() {
        val (store, outbox, answers) = parts()
        val made = answers.answer("POST", "/api/books/b1/bookmarks", body("""{"kind":"cfi","value":"epubcfi(/6/2)"}"""))
        assertEquals(201, made.status)
        assertEquals("offline-1", made.body.textAt("id"))
        assertEquals("2026-10-04T03:00:00Z", made.body.textAt("created_at"))
        val listed = { body(store.answer("/api/books/b1/bookmarks")!!).jsonObject["bookmarks"]!!.jsonArray }
        assertEquals(2, listed().size)

        assertEquals(204, answers.answer("DELETE", "/api/books/b1/bookmarks/offline-1", null).status)
        assertEquals(1, listed().size)
        assertEquals(listOf("POST" to "offline-1", "DELETE" to null), outbox.all().map { it.method to it.madeAs })
    }

    @Test
    fun `finishing offline marks the kept book, and a write the server took moves the kept answers too`() {
        val (store, outbox, answers) = parts()
        val said = answers.answer("POST", "/api/books/b1/finished", null)
        assertEquals("1", said.body.textAt("times_finished"))
        assertEquals("true", body(store.answer("/api/books/b1")!!).textAt("finished"))

        val served = body("""{"id":"h7","kind":"cfi","value":"epubcfi(/6/2)","color":"yellow"}""")
        answers.wrote("POST", "/api/books/b1/highlights", body("""{"kind":"cfi"}"""), served)
        val highlights = body(store.answer("/api/books/b1/highlights")!!).jsonObject["highlights"]!!.jsonArray
        assertEquals("h7", highlights.single().textAt("id"))
        assertEquals(1, outbox.all().size, "only the offline finish waits; the server had the highlight")
    }

    @Test
    fun `the kept books, answers and writes outlive the app, and another reader's sign-in clears them`() {
        val (_, outbox, answers) = parts()
        answers.answer("PUT", "/api/books/b1/position", body("""{"kind":"cfi","value":"x"}"""))
        val again = OfflineStore(File(dir, "offline.json")) { now }
        assertEquals("The Monster Men", again.book("b1")?.title)
        assertEquals(1, Outbox(File(dir, "outbox.json"), again).all().size)

        assertTrue(again.ownedBy("http://a|ann").not(), "a first owner has nobody's books to clear")
        assertTrue(again.ownedBy("http://a|bob"))
        assertNull(again.book("b1"))
        outbox.clear()
        assertTrue(outbox.all().isEmpty())
    }

    private companion object {
        val KEPT =
            mapOf(
                "/api/books/b1" to """{"id":"b1","title":"The Monster Men","finished":false,"times_finished":0}""",
                "/api/books/b1/position" to """{"kind":"cfi","value":"epubcfi(/6/2)","seconds":0}""",
                "/api/books/b1/bookmarks" to """{"bookmarks":[{"id":"bm1","kind":"cfi","value":"epubcfi(/6/2)"}]}""",
                "/api/books/b1/highlights" to """{"highlights":[]}""",
            )
    }
}

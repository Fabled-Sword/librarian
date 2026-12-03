package com.fabledsword.librarian.offline

import com.fabledsword.librarian.api.httpClient
import com.fabledsword.librarian.testing.base
import com.fabledsword.librarian.testing.json
import com.fabledsword.librarian.testing.testSession
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import kotlin.test.assertEquals

class ReplayTest {
    @TempDir
    lateinit var dir: File

    private val server = MockWebServer()
    private val session = testSession()

    init {
        session.signedIn(server.base(), "tok-1", "reader")
    }

    @AfterEach
    fun stop() = server.shutdown()

    private fun parts(): Pair<Outbox, Replay> {
        val store = OfflineStore(File(dir, "offline.json"))
        val outbox = Outbox(File(dir, "outbox.json"), store)
        return outbox to Replay(httpClient(session), outbox)
    }

    @Test
    fun `writes go in order, a thing made offline is named by the server, and later writes use its name`() {
        val (outbox, replay) = parts()
        outbox.queue(Pending("POST", "/api/books/b1/bookmarks", """{"kind":"cfi"}""", madeAs = "offline-1"))
        outbox.queue(Pending("DELETE", "/api/books/b1/bookmarks/offline-1"))
        outbox.queue(Pending("PUT", "/api/books/b1/position", """{"value":"x","at":"2026-10-04T02:00:00Z"}"""))
        server.enqueue(json("""{"id":"srv-9","kind":"cfi"}""", 201))
        server.enqueue(MockResponse().setResponseCode(204))
        server.enqueue(json("{}"))

        assertEquals(3, runBlocking { replay.run() })
        assertEquals("/api/books/b1/bookmarks", server.takeRequest().path)
        val delete = server.takeRequest()
        assertEquals("DELETE /api/books/b1/bookmarks/srv-9", "${delete.method} ${delete.path}")
        val place = server.takeRequest()
        assertEquals("Bearer tok-1", place.getHeader("Authorization"))
        assertEquals("""{"value":"x","at":"2026-10-04T02:00:00Z"}""", place.body.readUtf8())
        assertEquals(emptyList(), outbox.all())
    }

    @Test
    fun `a refused write is dropped, and one the server could not take waits, first, for next time`() {
        val (outbox, replay) = parts()
        outbox.queue(Pending("POST", "/api/books/gone/finished"))
        outbox.queue(Pending("PUT", "/api/books/b1/position", "{}"))
        outbox.queue(Pending("PUT", "/api/books/b2/position", "{}"))
        server.enqueue(json("""{"error":{"code":"not_found","message":"No such book."}}""", 404))
        server.enqueue(json("""{"error":{"code":"internal","message":"Later."}}""", 503))

        assertEquals(0, runBlocking { replay.run() })
        assertEquals(listOf("/api/books/b1/position", "/api/books/b2/position"), outbox.all().map { it.path })

        // Something made offline that the server never took leaves nothing to change.
        outbox.queue(Pending("DELETE", "/api/books/b1/bookmarks/offline-7"))
        server.shutdown()
        assertEquals(0, runBlocking { replay.run() })
        assertEquals(3, outbox.all().size)
    }

    @Test
    fun `a write the server asks to be sent again later waits for the next try`() {
        val (outbox, replay) = parts()
        outbox.queue(Pending("PUT", "/api/books/b1/position", "{}"))
        server.enqueue(json("""{"error":{"code":"too_many","message":"Slow down."}}""", 429))
        server.enqueue(json("{}"))

        assertEquals(0, runBlocking { replay.run() })
        assertEquals(listOf("/api/books/b1/position"), outbox.all().map { it.path })
        assertEquals(1, runBlocking { replay.run() })
        assertEquals(emptyList(), outbox.all())
    }
}

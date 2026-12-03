package com.fabledsword.librarian.player

import com.fabledsword.librarian.api.Chapter
import com.fabledsword.librarian.api.PlaybackApi
import com.fabledsword.librarian.api.Track
import com.fabledsword.librarian.api.httpClient
import com.fabledsword.librarian.api.retrofit
import com.fabledsword.librarian.offline.OfflineAnswers
import com.fabledsword.librarian.offline.OfflineStore
import com.fabledsword.librarian.offline.Outbox
import com.fabledsword.librarian.testing.base
import com.fabledsword.librarian.testing.envelope
import com.fabledsword.librarian.testing.json
import com.fabledsword.librarian.testing.testSession
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.double
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.mockwebserver.MockWebServer
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.time.Instant
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class PositionSaverTest {
    @TempDir
    lateinit var dir: File

    private val server = MockWebServer()
    private val session = testSession()
    private val saver: PositionSaver
    private val timeline =
        Timeline(
            listOf(Track(id = "t", streamUrl = "/api/media/t/stream", durationSeconds = 1000.0)),
            listOf(Chapter(0, "Prologue", 0.0, 100.0), Chapter(1, "One", 100.0, 1000.0)),
        )

    private val api = retrofit(httpClient(session)).create(PlaybackApi::class.java)

    init {
        saver = PositionSaver(api) { AT }
        session.signedIn(server.base(), "tok-1", "reader")
    }

    @AfterEach
    fun stop() = server.shutdown()

    private fun ok() = server.enqueue(json("""{"kind":"seconds","value":"0","seconds":0}"""))

    @Test
    fun `a position is sent with its percentage, its chapter and when it was seen`() {
        ok()
        assertTrue(runBlocking { saver.save("e1", 250.0, timeline) })
        val sent = server.takeRequest()
        assertEquals("PUT", sent.method)
        assertEquals("/api/books/e1/position", sent.path)
        val body = Json.parseToJsonElement(sent.body.readUtf8()).jsonObject
        assertEquals(250.0, body.getValue("seconds").jsonPrimitive.double)
        assertEquals(25.0, body.getValue("progress_pct").jsonPrimitive.double)
        assertEquals("One", body.getValue("label").jsonPrimitive.content)
        assertEquals("2026-10-04T02:00:00Z", body.getValue("at").jsonPrimitive.content)
        // Left out when false, as a default is; the server reads its absence as false.
        assertNull(body["stopped"])
    }

    @Test
    fun `the same second is not sent twice, but a stop is said once`() {
        ok()
        ok()
        runBlocking {
            assertTrue(saver.save("e1", 250.0, timeline))
            assertFalse(saver.save("e1", 250.4, timeline))
            assertTrue(saver.save("e1", 250.4, timeline, stopped = true))
            assertFalse(saver.save("e1", 250.4, timeline, stopped = true))
        }
        assertEquals(2, server.requestCount)
    }

    @Test
    fun `a write the server did not take is tried again next time, and another book starts afresh`() {
        server.enqueue(envelope(500, "internal", "Not now."))
        ok()
        ok()
        runBlocking {
            assertFalse(saver.save("e1", 250.0, timeline))
            assertTrue(saver.save("e1", 250.0, timeline))
            assertTrue(saver.save("e2", 250.0, timeline))
        }
        assertEquals(3, server.requestCount)
    }

    @Test
    fun `a place the server could not take now is kept to be sent until it is taken, a refused one is not`() {
        val store = OfflineStore(File(dir, "offline.json"))
        val outbox = Outbox(File(dir, "outbox.json"), store)
        val keeping = PositionSaver(api, OfflineAnswers(store, outbox)) { AT }
        server.enqueue(envelope(503, "unavailable", "Starting up."))
        server.enqueue(envelope(429, "too_many", "Slow down."))
        server.enqueue(envelope(400, "invalid", "No."))
        runBlocking {
            assertFalse(keeping.save("e1", 250.0, timeline, stopped = true))
            assertFalse(keeping.save("e2", 10.0, timeline))
            assertFalse(keeping.save("e3", 20.0, timeline))
        }
        assertEquals(listOf("/api/books/e1/position", "/api/books/e2/position"), outbox.all().map { it.path })
        val kept = Json.parseToJsonElement(checkNotNull(outbox.all().first().body)).jsonObject
        assertEquals(250.0, kept.getValue("seconds").jsonPrimitive.double)
        assertEquals("2026-10-04T02:00:00Z", outbox.all().first().at)
    }

    private companion object {
        val AT: Instant = Instant.parse("2026-10-04T02:00:00Z")
    }
}

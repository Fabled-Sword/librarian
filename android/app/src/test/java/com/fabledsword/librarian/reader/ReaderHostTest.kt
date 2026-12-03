package com.fabledsword.librarian.reader

import com.fabledsword.librarian.api.httpClient
import com.fabledsword.librarian.testing.MemoryPrefs
import com.fabledsword.librarian.testing.base
import com.fabledsword.librarian.testing.envelope
import com.fabledsword.librarian.testing.json
import com.fabledsword.librarian.testing.testSession
import com.fabledsword.librarian.testing.textAt
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class ReaderHostTest {
    private val server = MockWebServer()
    private val session = testSession()
    private val host = ReaderHost(httpClient(session))

    init {
        session.signedIn(server.base(), "tok-1", "reader")
    }

    @AfterEach
    fun stop() = server.shutdown()

    private fun ask(text: String) =
        Json.parseToJsonElement(runBlocking { host.answer(readerMessage(text)!!) }).jsonObject

    @Test
    fun `a request is sent with the reader's token and answered with the server's status and body`() {
        server.enqueue(json("""{"kind":"cfi","value":"epubcfi(/6/4)"}"""))
        val answer =
            ask("""{"type":"request","id":7,"method":"PUT","path":"/api/books/b1/position","body":{"kind":"cfi"}}""")
        assertEquals("response", answer.textAt("type"))
        assertEquals(7, answer["id"]?.jsonPrimitive?.int)
        assertEquals(200, answer["status"]?.jsonPrimitive?.int)
        assertEquals("cfi", answer["body"].textAt("kind"))
        val sent = server.takeRequest()
        assertEquals("PUT", sent.method)
        assertEquals("/api/books/b1/position", sent.path)
        assertEquals("Bearer tok-1", sent.getHeader("Authorization"))
        assertEquals("""{"kind":"cfi"}""", sent.body.readUtf8())
    }

    @Test
    fun `a refusal goes back as the server gave it, envelope and all`() {
        server.enqueue(envelope(404, "not_found", "No such book."))
        val answer = ask("""{"type":"request","id":1,"method":"GET","path":"/api/books/nope"}""")
        assertEquals(404, answer["status"]?.jsonPrimitive?.int)
        assertEquals("not_found", answer["body"].textAt("error", "code"))
    }

    @Test
    fun `no server is status 0, and the reader may ask only the API`() {
        server.shutdown()
        assertEquals(
            0,
            ask("""{"type":"request","id":2,"method":"GET","path":"/api/books/b1"}""")["status"]?.jsonPrimitive?.int,
        )
        val elsewhere = ask("""{"type":"request","id":3,"method":"GET","path":"/admin"}""")
        assertEquals(403, elsewhere["status"]?.jsonPrimitive?.int)
        assertNull(elsewhere["body"])
    }

    @Test
    fun `the page's own fetch of the book's file goes with the token, and its range comes back`() {
        server.enqueue(
            MockResponse()
                .setResponseCode(206)
                .setHeader("Content-Type", "application/pdf")
                .setHeader("Content-Range", "bytes 0-3/9000")
                .setBody("%PDF"),
        )
        val got = host.fetch("/api/media/f1/stream", "bytes=0-3")!!
        assertEquals(206, got.status)
        assertEquals("application/pdf", got.mime)
        assertEquals("bytes 0-3/9000", got.headers["Content-Range"])
        assertEquals("%PDF", got.body.use { it.readBytes().decodeToString() })
        val sent = server.takeRequest()
        assertEquals("Bearer tok-1", sent.getHeader("Authorization"))
        assertEquals("bytes=0-3", sent.getHeader("Range"))
    }

    @Test
    fun `only the server's own API is the page's to fetch through the app`() {
        val at = "http://books.lan/librarian"
        assertEquals("/api/media/f1/stream", apiPathOf("$at/api/media/f1/stream", at))
        assertEquals("/api/media/f1/stream", apiPathOf("$at/api/media/f1/stream", "$at/"))
        assertNull(apiPathOf("$at/_app/immutable/start.js", at))
        assertNull(apiPathOf("http://elsewhere.lan/api/media/f1/stream", at))
    }

    @Test
    fun `messages are JSON text, and anything else is no message`() {
        assertEquals("ready", readerMessage("""{"type":"ready","version":1}""")?.type())
        assertNull(readerMessage("not json"))
        assertNull(readerMessage("[1,2]"))
        val connect = Json.parseToJsonElement(connectMessage(curl = true)).jsonObject
        assertEquals(CONNECT, connect.textAt("type"))
        assertEquals(BRIDGE_VERSION, connect["version"]?.jsonPrimitive?.int)
        assertEquals("true", connect.textAt("curl"))
        val turn = Json.parseToJsonElement(turnMessage(-1, animate = false)).jsonObject
        assertEquals(-1, turn["dir"]?.jsonPrimitive?.int)
        assertEquals("false", turn.textAt("animate"))
    }

    @Test
    fun `the channel is offered again until the reader answers on one, and the rest are closed`() {
        val closed = mutableListOf<String>()
        val offers = Offers<String>(limit = 3) { closed += it }
        assertTrue(offers.due())
        offers.offered("first")
        offers.offered("second")
        // An answer on a channel never offered is nobody's.
        assertFalse(offers.take("stranger"))
        assertTrue(offers.take("second"))
        assertEquals("second", offers.taken)
        assertEquals(listOf("first"), closed)
        // Taken: no more offers, and a late answer on another changes nothing.
        assertFalse(offers.due())
        assertFalse(offers.take("first"))
        offers.closeAll()
        assertEquals(listOf("first", "second"), closed)
        assertNull(offers.taken)
    }

    @Test
    fun `offers stop at their limit when the reader never answers`() {
        val offers = Offers<Int>(limit = 2) {}
        offers.offered(1)
        offers.offered(2)
        assertFalse(offers.due())
    }

    @Test
    fun `the page curl is on until the reader turns it off`() {
        val prefs = ReaderPrefs(MemoryPrefs())
        assertTrue(prefs.curl())
        prefs.rememberCurl(false)
        assertFalse(prefs.curl())
        prefs.rememberCurl(true)
        assertTrue(prefs.curl())
    }
}

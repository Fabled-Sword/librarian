package com.fabledsword.librarian.player

import com.fabledsword.librarian.api.PlaybackApi
import com.fabledsword.librarian.api.httpClient
import com.fabledsword.librarian.api.retrofit
import com.fabledsword.librarian.offline.KeptBook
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
import kotlin.test.assertEquals
import kotlin.test.assertNull

class AudioMarksTest {
    @TempDir
    lateinit var dir: File

    private val server = MockWebServer()
    private val session = testSession()
    private val api = retrofit(httpClient(session)).create(PlaybackApi::class.java)

    init {
        session.signedIn(server.base(), "tok-1", "reader")
    }

    @AfterEach
    fun stop() = server.shutdown()

    @Test
    fun `a recording's bookmarks come in book order, and a reader's ebook places are left out`() {
        server.enqueue(json(LISTED))
        val marks = runBlocking { AudioMarks(api).list("b1") }
        assertEquals(listOf("Prologue", "Chapter 20"), marks?.map { it.label })
        assertEquals(listOf(12.0, 4523.0), marks?.map { it.at })
        assertEquals("/api/books/b1/bookmarks", server.takeRequest().path)
    }

    @Test
    fun `a place is marked at its second, named, and the list read again`() {
        server.enqueue(json("""{"id":"m3","kind":"seconds","value":"300.000","label":"One"}""", 201))
        server.enqueue(json(LISTED))
        val marks = runBlocking { AudioMarks(api).add("b1", 300.0, "One", 0.3) }
        val sent = server.takeRequest()
        assertEquals("POST", sent.method)
        val body = Json.parseToJsonElement(sent.body.readUtf8()).jsonObject
        assertEquals("seconds", body.getValue("kind").jsonPrimitive.content)
        assertEquals(300.0, body.getValue("seconds").jsonPrimitive.double)
        assertEquals("One", body.getValue("label").jsonPrimitive.content)
        assertEquals(0.3, body.getValue("fraction").jsonPrimitive.double)
        assertEquals(2, marks?.size)
    }

    @Test
    fun `a kept book is marked with no server, and the mark waits to be sent`() {
        val store = OfflineStore(File(dir, "offline.json"))
        val outbox = Outbox(File(dir, "outbox.json"), store)
        store.keep(KeptBook("b1", "The Outlaw of Torn"), mapOf("/api/books/b1" to """{"id":"b1"}"""))
        val marks = AudioMarks(api, OfflineAnswers(store, outbox))
        server.enqueue(json(LISTED))
        server.enqueue(envelope(503, "unavailable", "Starting up."))
        val after =
            runBlocking {
                marks.list("b1")
                marks.add("b1", 100.0, "Two", null)
            }
        // The one made offline reads its second from what was sent: the server has not answered.
        assertEquals(listOf(12.0, 100.0, 4523.0), after?.map { it.at })
        assertEquals(listOf("POST /api/books/b1/bookmarks"), outbox.all().map { "${it.method} ${it.path}" })
    }

    @Test
    fun `a book not kept, with no server, has no list to show rather than an empty one`() {
        val store = OfflineStore(File(dir, "offline.json"))
        val marks = AudioMarks(api, OfflineAnswers(store, Outbox(File(dir, "outbox.json"), store)))
        server.enqueue(envelope(503, "unavailable", "Starting up."))
        assertNull(runBlocking { marks.list("b9") })
    }

    private companion object {
        const val LISTED =
            """{"bookmarks":[""" +
                """{"id":"m2","kind":"seconds","value":"4523.000","label":"Chapter 20"},""" +
                """{"id":"m9","kind":"cfi","value":"epubcfi(/6/4)","label":"Read here"},""" +
                """{"id":"m1","kind":"seconds","value":"12.000","label":"Prologue"}]}"""
    }
}

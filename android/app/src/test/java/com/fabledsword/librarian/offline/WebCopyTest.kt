package com.fabledsword.librarian.offline

import com.fabledsword.librarian.api.httpClient
import com.fabledsword.librarian.testing.base
import com.fabledsword.librarian.testing.json
import com.fabledsword.librarian.testing.testSession
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class WebCopyTest {
    @TempDir
    lateinit var dir: File

    private val server = MockWebServer()
    private val session = testSession()
    private var build = "b1"

    init {
        session.signedIn(server.base(), "tok-1", "reader")
        server.dispatcher =
            object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse =
                    when (request.requestUrl?.encodedPath) {
                        "/api/client/web" ->
                            json("""{"build":"$build","files":[{"path":"/_app/start.js","size":9}]}""")
                        "/_app/start.js" -> MockResponse().setBody("start();")
                        "/books/offline/read" ->
                            MockResponse()
                                .setHeader("Content-Security-Policy", "default-src 'self'")
                                .setBody("<html>shell</html>")
                        else -> MockResponse().setResponseCode(404)
                    }
            }
    }

    @AfterEach
    fun stop() = server.shutdown()

    @Test
    fun `the reader's page is copied whole and served in its place, with its policy`() {
        val copy = WebCopy(dir, httpClient(session))
        assertNull(copy.serve("/_app/start.js"), "nothing is served before there is a copy")
        assertTrue(runBlocking { copy.ensure() })
        assertEquals("b1", copy.current())

        val shell = copy.serve("/books/abc/read?embed")!!
        assertEquals("text/html", shell.mime)
        assertEquals("default-src 'self'", shell.headers["Content-Security-Policy"])
        assertEquals("<html>shell</html>", shell.file.readText())
        val script = copy.serve("/_app/start.js")!!
        assertEquals("text/javascript", script.mime)
        assertEquals("start();", script.file.readText())
        assertNull(copy.serve("/_app/../../outbox.json"))
        assertNull(copy.serve("/_app/missing.js"))
    }

    @Test
    fun `a new build is copied in place of the old, and a server that is gone is stood in for`() {
        val copy = WebCopy(dir, httpClient(session))
        runBlocking { copy.ensure() }
        build = "b2"
        assertTrue(runBlocking { copy.ensure() })
        assertEquals("b2", copy.current())
        assertFalse(File(dir, "b1").exists(), "the old copy is cleared once the new one is current")

        server.shutdown()
        val offline = WebCopy(dir, httpClient(session))
        assertFalse(runBlocking { offline.ensure() })
        assertEquals("start();", offline.serve("/_app/start.js")?.file?.readText())
    }
}

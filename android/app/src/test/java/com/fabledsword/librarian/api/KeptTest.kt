package com.fabledsword.librarian.api

import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionState
import com.fabledsword.librarian.testing.base
import com.fabledsword.librarian.testing.json
import com.fabledsword.librarian.testing.testSession
import kotlinx.coroutines.runBlocking
import okhttp3.Request
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import java.io.File
import java.io.IOException
import kotlin.io.path.createTempDirectory
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith

// The library's pages with no network.
class KeptTest {
    private val server = MockWebServer()
    private val session: Session = testSession()
    private val dir: File = createTempDirectory("kept").toFile()
    private val cache = keptAnswers(File(dir, "answers"))
    private val owner = KeptOwner(cache, File(dir, "owner"))
    private val kept =
        keptClient(httpClient(session), cache, owner) {
            (session.state.value as? SessionState.SignedIn)?.let { "${it.server}|${it.username}" }
        }
    private val api = librarianApi(kept)
    private val saved = librarianApi(savedOnly(kept))

    @AfterEach
    fun stop() {
        runCatching { server.shutdown() }
        dir.deleteRecursively()
    }

    /** As the server sends it: no-store, for a cache in front of it. */
    private fun answer() = json(ME).setHeader("Cache-Control", "no-store")

    @Test
    fun `with the server gone, a page is answered as it last was`() {
        server.enqueue(answer())
        session.signedIn(server.base(), "tok-1", "reader")
        assertEquals("reader", runBlocking { api.me() }.username)
        server.shutdown()
        assertEquals("reader", runBlocking { apiCall { api.me() } }.username)
    }

    @Test
    fun `with the server gone and nothing kept, the call fails as unreachable`() {
        server.enqueue(answer())
        session.signedIn(server.base(), "tok-1", "reader")
        server.shutdown()
        assertFailsWith<ApiFailure.Unreachable> { runBlocking { apiCall { api.me() } } }
    }

    @Test
    fun `online, the server is asked every time, and what was kept is drawn without asking`() {
        server.enqueue(answer())
        server.enqueue(answer())
        session.signedIn(server.base(), "tok-1", "reader")
        // Nothing kept yet: the saved page is a failed load, not a request.
        val nothing = assertFailsWith<ApiFailure.Server> { runBlocking { apiCall { saved.me() } } }
        assertEquals(HTTP_GATEWAY_TIMEOUT, nothing.status)
        assertEquals(0, server.requestCount)

        runBlocking { api.me() }
        runBlocking { api.me() }
        assertEquals(2, server.requestCount)
        assertEquals("reader", runBlocking { saved.me() }.username)
        assertEquals(2, server.requestCount)
    }

    @Test
    fun `another reader signing in does not open on the last one's answers`() {
        server.enqueue(answer())
        session.signedIn(server.base(), "tok-1", "reader")
        runBlocking { api.me() }
        session.signedIn(server.base(), "tok-2", "someone-else")
        assertFailsWith<ApiFailure.Server> { runBlocking { apiCall { saved.me() } } }
        // The same reader back again keeps theirs.
        server.enqueue(answer())
        runBlocking { api.me() }
        session.signedOut()
        session.signedIn(server.base(), "tok-3", "someone-else")
        assertEquals("reader", runBlocking { saved.me() }.username)
    }

    @Test
    fun `a book's file is never kept, only the pages about it`() {
        server.enqueue(MockResponse().setHeader("Content-Type", "audio/mp4").setBody("audio"))
        session.signedIn(server.base(), "tok-1", "reader")
        val file = Request.Builder().url(PLACEHOLDER_BASE + "api/books/b1/tracks/1/file").build()
        kept.newCall(file).execute().use { assertEquals(200, it.code) }
        server.shutdown()
        assertFailsWith<IOException> { kept.newCall(file).execute().close() }
    }

    private companion object {
        const val HTTP_GATEWAY_TIMEOUT = 504
        const val ME = """{"id":"u1","username":"reader","display_name":"Reader","is_admin":false}"""
    }
}

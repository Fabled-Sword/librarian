package com.fabledsword.librarian.api

import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionState
import com.fabledsword.librarian.testing.base
import com.fabledsword.librarian.testing.envelope
import com.fabledsword.librarian.testing.json
import com.fabledsword.librarian.testing.testSession
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.MockWebServer
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertIs
import kotlin.test.assertNotNull
import kotlin.test.assertNull

class NetworkTest {
    private val server = MockWebServer()
    private val session: Session = testSession()
    private val api = librarianApi(httpClient(session))

    @AfterEach
    fun stop() = server.shutdown()

    @Test
    fun `a call goes to the signed-in server, under its sub-path, with the token`() {
        server.enqueue(json(ME))
        session.signedIn(server.base("/librarian"), "tok-1", "reader")
        runBlocking { api.me() }
        val sent = server.takeRequest()
        assertEquals("/librarian/api/auth/me", sent.path)
        assertEquals("Bearer tok-1", sent.getHeader("Authorization"))
    }

    @Test
    fun `a server at the root takes the path as it is`() {
        server.enqueue(json(ME))
        session.signedIn(server.base(), "tok-1", "reader")
        runBlocking { api.me() }
        assertEquals("/api/auth/me", server.takeRequest().path)
    }

    @Test
    fun `an address the reader typed is never sent the token`() {
        server.enqueue(json("""{"open":false,"closes_at":null}"""))
        session.signedIn(server.base(), "tok-1", "reader")
        runBlocking { api.setupStatus(server.base() + "/api/auth/setup") }
        assertNull(server.takeRequest().getHeader("Authorization"))
    }

    @Test
    fun `a refused token sends the app back to sign-in, saying why`() {
        server.enqueue(envelope(401, "unauthorized", "Sign in to continue."))
        session.signedIn(server.base(), "tok-1", "reader")
        val failure = assertFailsWith<ApiFailure.Server> { runBlocking { apiCall { api.me() } } }
        assertEquals("unauthorized", failure.code)
        assertNotNull(assertIs<SessionState.SignedOut>(session.state.value).notice)
    }

    @Test
    fun `with no server signed in, a call fails as one that could not be sent`() {
        assertFailsWith<ApiFailure.Unreachable> { runBlocking { apiCall { api.me() } } }
    }

    private companion object {
        const val ME = """{"id":"u1","username":"reader","display_name":"Reader","is_admin":false}"""
    }
}

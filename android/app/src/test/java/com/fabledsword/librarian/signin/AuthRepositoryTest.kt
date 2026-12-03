package com.fabledsword.librarian.signin

import com.fabledsword.librarian.api.LocalNetwork
import com.fabledsword.librarian.api.httpClient
import com.fabledsword.librarian.api.librarianApi
import com.fabledsword.librarian.session.SessionState
import com.fabledsword.librarian.testing.MemoryPrefs
import com.fabledsword.librarian.testing.base
import com.fabledsword.librarian.testing.envelope
import com.fabledsword.librarian.testing.json
import com.fabledsword.librarian.testing.testSession
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import java.net.InetAddress
import kotlin.test.assertContains
import kotlin.test.assertEquals
import kotlin.test.assertIs
import kotlin.test.assertNull

class AuthRepositoryTest {
    private val server = MockWebServer()
    private val other = MockWebServer()
    private val prefs = MemoryPrefs()
    private val session = testSession(prefs)
    private val auth = AuthRepository(librarianApi(httpClient(session)), session)

    @AfterEach
    fun stop() {
        server.shutdown()
        other.shutdown()
    }

    @Test
    fun `a Librarian is recognised at the address typed, and its version read`() {
        server.dispatcher = librarian
        val found = runBlocking { auth.find(server.base() + "/") }
        assertEquals(Found.Server(server.base(), "fa3a57f"), found)
    }

    @Test
    fun `a web server that is not a Librarian is named as one`() {
        for (answer in listOf(MockResponse().setBody("<html>Welcome</html>"), MockResponse().setResponseCode(404))) {
            server.enqueue(answer)
            val found = runBlocking { auth.find(server.base()) }
            assertContains(assertIs<Found.Problem>(found).message, "not a Fabled Librarian server")
        }
    }

    @Test
    fun `the first candidate that answers as a Librarian is the server`() {
        server.dispatcher = librarian
        val found = runBlocking { auth.findAmong(listOf(NOTHING, server.base())) }
        assertEquals(Found.Server(server.base(), "fa3a57f"), found)
    }

    @Test
    fun `when none is a Librarian, the one that answered says what it is`() {
        other.dispatcher = notLibrarian
        for (candidates in listOf(listOf(NOTHING, other.base()), listOf(other.base(), NOTHING))) {
            val found = runBlocking { auth.findAmong(candidates) }
            assertContains(assertIs<Found.Problem>(found).message, "not a Fabled Librarian server")
        }
    }

    @Test
    fun `when nothing answers, every address tried is named`() {
        val second = NOTHING.replace("http://", "https://")
        val found = runBlocking { auth.findAmong(listOf(second, NOTHING)) }
        assertEquals(Found.Problem("Nothing answered at $second or $NOTHING."), found)
    }

    @Test
    fun `an address that cannot be one is refused before anything is asked`() {
        assertIs<Found.Problem>(runBlocking { auth.find("ftp://books.lan") })
        assertEquals(0, server.requestCount)
    }

    @Test
    fun `a plain-HTTP address on the internet is refused before anything is asked, and why is said`() {
        // The mock server is on loopback; this resolver says it is on the internet.
        val public = LocalNetwork { _ -> listOf(InetAddress.getByName("93.184.216.34")) }
        val strict = AuthRepository(librarianApi(httpClient(session, public)), session, public)
        server.dispatcher = librarian

        val found = runBlocking { strict.find(server.base()) }
        assertEquals(Found.Problem(LocalNetwork.REFUSED), found)
        assertEquals(LocalNetwork.REFUSED, runBlocking { strict.signIn(server.base(), "reader", "pw") })
        assertEquals(0, server.requestCount, "a password went to a public server over plain HTTP")
    }

    @Test
    fun `signing in keeps the token, sealed, and asks for the long session`() {
        server.enqueue(json(LOGIN))
        val problem = runBlocking { auth.signIn(server.base(), " reader ", "pw") }
        assertNull(problem)
        assertEquals(SessionState.SignedIn(server.base(), "tok-xyz", "reader"), session.state.value)
        val sent = server.takeRequest()
        assertEquals("/api/auth/login", sent.path)
        val body = sent.body.readUtf8()
        assertContains(body, "\"username\":\"reader\"")
        assertContains(body, "\"remember\":true")
        assertEquals(false, prefs.values.values.any { "tok-xyz" in it })
    }

    @Test
    fun `a wrong password says so in the server's words, and nothing is kept`() {
        server.enqueue(envelope(401, "invalid_credentials", "That username and password do not match."))
        val problem = runBlocking { auth.signIn(server.base(), "reader", "wrong") }
        assertEquals("That username and password do not match.", problem)
        assertEquals(SessionState.SignedOut(), session.state.value)
    }

    @Test
    fun `signing out ends the session on the server and forgets it here`() {
        server.enqueue(MockResponse().setResponseCode(204))
        session.signedIn(server.base(), "tok-xyz", "reader")
        runBlocking { auth.signOut() }
        val sent = server.takeRequest()
        assertEquals("/api/auth/logout", sent.path)
        assertEquals("Bearer tok-xyz", sent.getHeader("Authorization"))
        assertEquals(SessionState.SignedOut(), session.state.value)
        assertNull(prefs.get("token"))
    }

    @Test
    fun `signing out works with the server gone`() {
        session.signedIn(NOTHING, "tok-xyz", "reader")
        runBlocking { auth.signOut() }
        assertEquals(SessionState.SignedOut(), session.state.value)
    }

    private companion object {
        // Port 1: nothing listens there, so the connection is refused at once.
        const val NOTHING = "http://127.0.0.1:1"
        const val LOGIN =
            """{"user":{"id":"u1","username":"reader","display_name":"Reader","is_admin":false,""" +
                """"manages_any":false,"languages":["en"],"created_at":"2026-10-04T00:00:00Z"},""" +
                """"token":"tok-xyz","expires_at":"2026-11-03T00:00:00Z"}"""

        val librarian =
            object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse =
                    when (request.path) {
                        "/api/auth/setup" -> json("""{"open":false,"closes_at":null}""")
                        "/version" -> json("""{"version":"fa3a57f"}""")
                        else -> MockResponse().setResponseCode(404)
                    }
            }

        val notLibrarian =
            object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse =
                    MockResponse().setBody("<html>Router</html>")
            }
    }
}

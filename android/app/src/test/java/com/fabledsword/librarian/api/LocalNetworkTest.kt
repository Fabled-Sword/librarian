package com.fabledsword.librarian.api

import com.fabledsword.librarian.session.SessionState
import com.fabledsword.librarian.testing.MemoryPrefs
import com.fabledsword.librarian.testing.base
import com.fabledsword.librarian.testing.testSession
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import java.net.InetAddress
import java.net.UnknownHostException
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertTrue

/** No password or token over plain HTTP to a public address. */
class LocalNetworkTest {
    private val server = MockWebServer()

    @AfterEach
    fun stop() = server.shutdown()

    private fun resolvingTo(vararg addresses: String) =
        LocalNetwork { _ -> addresses.map { InetAddress.getByName(it) } }

    private val unresolvable = LocalNetwork { host -> throw UnknownHostException(host) }

    @Test
    fun `https is always allowed, wherever it goes`() {
        assertTrue(resolvingTo("93.184.216.34").mayCarryCredentials("https://books.example.com"))
    }

    @Test
    fun `plain http is allowed only to this network`() {
        for (local in listOf(
            "127.0.0.1",
            "10.0.0.8",
            "172.20.1.1",
            "192.168.1.5",
            "169.254.10.1",
            "100.100.1.1",
            "::1",
            "fd00::5",
        )) {
            assertTrue(resolvingTo(local).mayCarryCredentials("http://librarian.example.com"), local)
        }
        for (public in listOf("93.184.216.34", "100.128.0.1", "2606:2800:220:1::1")) {
            assertFalse(resolvingTo(public).mayCarryCredentials("http://librarian.example.com"), public)
        }
    }

    @Test
    fun `a name is decided by where it really goes, every address of it`() {
        // A public-looking name on a private address is local…
        assertTrue(resolvingTo("192.168.1.5").mayCarryCredentials("http://books.example.com"))
        // …a LAN-looking name on a public address is not…
        assertFalse(resolvingTo("93.184.216.34").mayCarryCredentials("http://librarian.internal"))
        // …and one public address among private ones is enough to refuse.
        assertFalse(resolvingTo("192.168.1.5", "93.184.216.34").mayCarryCredentials("http://books.example.com"))
    }

    @Test
    fun `a name that cannot be resolved is judged by its shape`() {
        for (host in listOf("librarian.internal", "nas.local", "books", "nas.home.arpa")) {
            assertTrue(unresolvable.mayCarryCredentials("http://$host:8080"), host)
        }
        assertFalse(unresolvable.mayCarryCredentials("http://books.example.com"))
    }

    @Test
    fun `a call to a saved plain-HTTP public server is stopped before it is sent, and the session ends`() {
        server.enqueue(MockResponse().setBody("{}"))
        val session = testSession(MemoryPrefs())
        session.signedIn(server.base(), "tok-xyz", "reader")
        // The mock server is on loopback; the resolver says it is on the internet.
        val api = librarianApi(httpClient(session, resolvingTo("93.184.216.34")))

        assertFailsWith<ApiFailure.Unreachable> { runBlocking { apiCall { api.me() } } }
        assertEquals(0, server.requestCount, "the token was sent to a public server over plain HTTP")
        val now = assertIs<SessionState.SignedOut>(session.state.value)
        assertEquals(LocalNetwork.REFUSED, now.notice)
    }

    @Test
    fun `a call to a plain-HTTP server on this network goes ahead`() {
        server.enqueue(MockResponse().setBody("""{"id":"u1","username":"reader","display_name":"Reader"}"""))
        val session = testSession(MemoryPrefs())
        session.signedIn(server.base(), "tok-xyz", "reader")
        val api = librarianApi(httpClient(session, resolvingTo("192.168.1.5")))

        runCatching { runBlocking { apiCall { api.me() } } }
        assertEquals(1, server.requestCount)
        assertIs<SessionState.SignedIn>(session.state.value)
    }
}

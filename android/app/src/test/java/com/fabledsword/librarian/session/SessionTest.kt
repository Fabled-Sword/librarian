package com.fabledsword.librarian.session

import com.fabledsword.librarian.testing.MemoryPrefs
import com.fabledsword.librarian.testing.ReversingCipher
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNotNull
import kotlin.test.assertNull

class SessionTest {
    private val prefs = MemoryPrefs()
    private val cipher = ReversingCipher()
    private val store = SessionStore(prefs, cipher)

    @Test
    fun `the token is not kept in the clear, and comes back after a restart`() {
        Session(store).signedIn("http://books.lan", "secret-token", "reader")
        assertFalse(prefs.values.values.any { "secret-token" in it }, "on disk: ${prefs.values}")
        val restarted = Session(SessionStore(prefs, cipher))
        assertEquals(SessionState.SignedIn("http://books.lan", "secret-token", "reader"), restarted.state.value)
    }

    @Test
    fun `a token this phone can no longer open is a sign-in, not a crash`() {
        store.save("http://books.lan", "secret-token", "reader")
        cipher.keyLost = true
        val state = Session(store).state.value
        assertNotNull(assertIs<SessionState.SignedOut>(state).notice)
        assertNull(prefs.get("token"))
        assertEquals("http://books.lan", store.lastServer())
    }

    @Test
    fun `signing out forgets the token and keeps the address and username`() {
        val session = Session(store)
        session.signedIn("http://books.lan", "secret-token", "reader")
        session.signedOut()
        assertEquals(SessionState.SignedOut(), session.state.value)
        assertEquals(SessionState.SignedOut(), store.load())
        assertEquals("http://books.lan", store.lastServer())
        assertEquals("reader", store.lastUsername())
    }

    @Test
    fun `a refusal of an earlier token leaves the new session alone`() {
        val session = Session(store)
        session.signedIn("http://books.lan", "new-token", "reader")
        session.ended("old-token")
        assertIs<SessionState.SignedIn>(session.state.value)
        session.ended("new-token")
        assertIs<SessionState.SignedOut>(session.state.value)
    }

    @Test
    fun `the token stays out of anything that prints the session`() {
        val state = SessionState.SignedIn("http://books.lan", "secret-token", "reader")
        assertFalse("secret-token" in state.toString())
    }
}

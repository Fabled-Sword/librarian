package com.fabledsword.librarian.testing

import com.fabledsword.librarian.session.Prefs
import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionStore
import com.fabledsword.librarian.session.TokenCipher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer

class MemoryPrefs : Prefs {
    val values = mutableMapOf<String, String>()

    override fun get(key: String): String? = values[key]

    override fun put(values: Map<String, String>) = this.values.putAll(values)

    override fun remove(key: String) {
        values.remove(key)
    }
}

/** Not encryption: reversible, and plainly not the token, which is all a test of the store needs. */
class ReversingCipher : TokenCipher {
    /** As when the Keystore key has gone. */
    var keyLost = false

    override fun seal(plain: ByteArray): ByteArray = plain.reversedArray()

    override fun open(sealed: ByteArray): ByteArray {
        check(!keyLost) { "the key is gone" }
        return sealed.reversedArray()
    }
}

fun testSession(prefs: Prefs = MemoryPrefs()): Session = Session(SessionStore(prefs, ReversingCipher()))

/** The server's address as the app keeps it: no trailing slash. */
fun MockWebServer.base(path: String = "/"): String = url(path).toString().trimEnd('/')

fun json(
    body: String,
    status: Int = 200,
): MockResponse =
    MockResponse()
        .setResponseCode(status)
        .setHeader("Content-Type", "application/json")
        .setBody(body)

/** The server's error envelope, as httpx.WriteError writes it. */
fun envelope(
    status: Int,
    code: String,
    message: String,
): MockResponse = json("""{"error":{"code":"$code","message":"$message"},"request_id":"test/1"}""", status)

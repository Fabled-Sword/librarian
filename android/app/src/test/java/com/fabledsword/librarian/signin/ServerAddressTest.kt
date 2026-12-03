package com.fabledsword.librarian.signin

import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs

class ServerAddressTest {
    private fun ok(typed: String) = assertIs<ServerAddress.Ok>(parseServerAddress(typed)).candidates

    @Test
    fun `an address with no scheme tries https and then http`() {
        assertEquals(
            listOf("https://librarian.internal", "http://librarian.internal"),
            ok("  librarian.internal "),
        )
    }

    @Test
    fun `a scheme the reader typed is the only one tried`() {
        assertEquals(listOf("http://librarian.internal"), ok("http://librarian.internal"))
        assertEquals(listOf("https://books.example.org"), ok("HTTPS://books.example.org"))
    }

    @Test
    fun `a port and a proxy sub-path are kept, a pasted api and trailing slashes are not`() {
        assertEquals(listOf("http://10.0.0.5:8080"), ok("http://10.0.0.5:8080/"))
        assertEquals(listOf("https://example.org/librarian"), ok("https://example.org/librarian/api/"))
    }

    @Test
    fun `the hint names every address that will be tried, in order`() {
        assertEquals(
            "Will try https://books.example.com, then http://books.example.com",
            addressHint(parseServerAddress("books.example.com")),
        )
        assertEquals("Will connect to http://books.lan", addressHint(parseServerAddress("http://books.lan")))
        assertEquals("Enter your server's address.", addressHint(parseServerAddress(" ")))
    }

    @Test
    fun `what is not an address says why`() {
        assertIs<ServerAddress.Invalid>(parseServerAddress("   "))
        assertIs<ServerAddress.Invalid>(parseServerAddress("ftp://example.org"))
        assertIs<ServerAddress.Invalid>(parseServerAddress("http://"))
        assertIs<ServerAddress.Invalid>(parseServerAddress("not an address"))
    }
}

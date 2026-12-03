package com.fabledsword.librarian.update

import com.fabledsword.librarian.api.ClientVersion
import com.fabledsword.librarian.api.httpClient
import com.fabledsword.librarian.api.librarianApi
import com.fabledsword.librarian.testing.base
import com.fabledsword.librarian.testing.envelope
import com.fabledsword.librarian.testing.json
import com.fabledsword.librarian.testing.testSession
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.SocketPolicy
import okio.Buffer
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.security.MessageDigest
import kotlin.test.assertContentEquals
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

class UpdateRepositoryTest {
    private val server = MockWebServer()
    private val session = testSession()
    private val api = librarianApi(httpClient(session))

    @TempDir
    lateinit var dir: File

    @AfterEach
    fun stop() = server.shutdown()

    private fun updates(
        installedCode: Long,
        installedName: String = "2026.10.01.0900",
    ) = UpdateRepository(api, dir, installedCode, installedName).also {
        session.signedIn(server.base(), "tok-1", "reader")
    }

    @Test
    fun `a higher ordering key is offered, an equal or lower one is not`() {
        val offered =
            """{"version":"2026.10.04.0100","code":3554000,"channel":"dev","apk_url":"/api/client/apk",""" +
                """"size_bytes":10,"sha256":"ab"}"""
        for ((installed, newer) in listOf(3553999L to true, 3554000L to false, 3554001L to false)) {
            server.enqueue(json(offered))
            val offer = runBlocking { updates(installed).check() }
            assertEquals(newer, offer is Offer.Newer, "installed $installed: $offer")
        }
        assertEquals("/api/client/version", server.takeRequest().path)
    }

    @Test
    fun `the same app built again at a later minute is not offered`() {
        // Every server image builds the app again: the code rises, the name
        // (the newest android/ commit) does not. Offered, it was offered forever.
        val rebuilt =
            """{"version":"2026.10.12.1820","code":3560000,"channel":"dev","apk_url":"/api/client/apk",""" +
                """"size_bytes":10,"sha256":"ab"}"""
        server.enqueue(json(rebuilt))
        assertEquals(Offer.Current, runBlocking { updates(3554000L, "2026.10.12.1820").check() })
        // The falsifier: the same server answer to an app of another name is an offer.
        server.enqueue(json(rebuilt))
        assertIs<Offer.Newer>(runBlocking { updates(3554000L, "2026.10.04.0100").check() })
    }

    @Test
    fun `a debug build is never offered an update, nor asks`() {
        val offer = runBlocking { UpdateRepository(api, dir, 1, "dev", offers = false).check() }
        assertEquals(Offer.Current, offer)
        assertEquals(0, server.requestCount)
    }

    @Test
    fun `a server with no app to offer offers nothing, and says nothing`() {
        server.enqueue(envelope(404, "no_client_apk", "This server has no Android app to offer."))
        assertEquals(Offer.Current, runBlocking { updates(1).check() })
    }

    @Test
    fun `the download is the build that was offered, all of it`() {
        val apk = ByteArray(200_000) { (it % 251).toByte() }
        server.enqueue(MockResponse().setBody(Buffer().write(apk)))
        val progress = mutableListOf<Float>()
        val download = runBlocking { updates(1).download(offer(apk, sha256(apk))) { progress += it } }
        val ready = assertIs<Download.Ready>(download)
        assertContentEquals(apk, ready.apk.readBytes())
        assertEquals(1f, progress.last())
        val sent = server.takeRequest()
        assertEquals("/api/client/apk", sent.path)
        assertEquals("Bearer tok-1", sent.getHeader("Authorization"))
    }

    @Test
    fun `a build already fetched is installed from what is here, and nothing is downloaded again`() {
        val apk = ByteArray(5_000) { (it % 13).toByte() }
        val offered = offer(apk, sha256(apk))
        val updates = updates(1)
        assertNull(updates.ready(offered))
        server.enqueue(MockResponse().setBody(Buffer().write(apk)))
        runBlocking { updates.download(offered) {} }
        assertContentEquals(apk, assertNotNull(updates.ready(offered)).readBytes())

        // The background fetch brought it; the reader's Update finds it.
        val again = runBlocking { updates.download(offered) {} }
        assertContentEquals(apk, assertIs<Download.Ready>(again).apk.readBytes())
        assertEquals(1, server.requestCount)

        // Another build's package is not this one's.
        assertNull(updates.ready(offered.copy(code = offered.code + 1)))
        runBlocking { updates.tidy() }
        assertNull(updates.ready(offered))
    }

    @Test
    fun `a download cut off partway is not taken for the build`() {
        val apk = ByteArray(50_000) { 3 }
        server.enqueue(
            MockResponse()
                .setBody(Buffer().write(apk))
                .setSocketPolicy(SocketPolicy.DISCONNECT_DURING_RESPONSE_BODY),
        )
        val offered = offer(apk, sha256(apk))
        val updates = updates(1)
        assertIs<Download.Problem>(runBlocking { updates.download(offered) {} })
        assertNull(updates.ready(offered))
        assertTrue(dir.listFiles().orEmpty().isEmpty(), "left behind: ${dir.listFiles()?.toList()}")
    }

    @Test
    fun `a download that is not the build offered is refused and not kept`() {
        val apk = ByteArray(1_000) { 7 }
        server.enqueue(MockResponse().setBody(Buffer().write(apk)))
        val download = runBlocking { updates(1).download(offer(apk, sha256(ByteArray(1_000) { 8 }))) {} }
        assertIs<Download.Problem>(download)
        assertFalse(dir.listFiles().orEmpty().any { it.length() > 0 }, "left behind: ${dir.listFiles()?.toList()}")
    }

    @Test
    fun `a refused download says why in the server's words`() {
        server.enqueue(envelope(429, "rate_limited", "Try again in a minute."))
        val download = runBlocking { updates(1).download(offer(ByteArray(1), "00")) {} }
        assertEquals("Try again in a minute.", assertIs<Download.Problem>(download).message)
    }

    @Test
    fun `the size and the test channel are said the way the web says them`() {
        val live = offer(ByteArray(0), "").copy(sizeBytes = 8_382_922)
        assertEquals("2026.10.04.0100 (test build) · 8 MB", describe(live))
        assertEquals("2026.10.04.0100 · 8 MB", describe(live.copy(channel = null)))
    }

    private fun offer(
        apk: ByteArray,
        sha256: String,
    ) = ClientVersion("2026.10.04.0100", 3554000, "dev", "/api/client/apk", apk.size.toLong(), sha256)

    private fun sha256(bytes: ByteArray): String =
        MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }
}

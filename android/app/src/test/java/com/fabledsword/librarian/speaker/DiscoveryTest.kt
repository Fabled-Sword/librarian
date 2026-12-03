package com.fabledsword.librarian.speaker

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import java.net.InetSocketAddress
import kotlin.concurrent.thread
import kotlin.test.assertContains
import kotlin.test.assertEquals
import kotlin.test.assertNull

class DiscoveryTest {
    private val server = MockWebServer()
    private val http = speakerHttpClient()

    @AfterEach
    fun stop() = server.shutdown()

    @Test
    fun `a search hears each speaker that answers, on the socket it was sent from`() {
        DatagramSocket(0, InetAddress.getLoopbackAddress()).use { speaker ->
            speaker.soTimeout = ANSWER_WITHIN_MS
            var asked = ""
            val answering =
                thread {
                    val buffer = ByteArray(PACKET_BYTES)
                    val packet = DatagramPacket(buffer, buffer.size)
                    runCatching { speaker.receive(packet) }.onSuccess {
                        asked = String(packet.data, 0, packet.length)
                        val answer = ANSWER.toByteArray()
                        speaker.send(DatagramPacket(answer, answer.size, packet.socketAddress))
                    }
                }
            val at = InetSocketAddress(InetAddress.getLoopbackAddress(), speaker.localPort)
            val heard =
                runBlocking {
                    coroutineScope {
                        val listening = CoroutineScope(Dispatchers.IO)
                        val ssdp = SsdpSearch(listening, at)
                        val first = async { withTimeout(ANSWER_WITHIN_MS.toLong()) { ssdp.answers.first() } }
                        // Subscribed before the search goes out, as the finder is.
                        delay(SUBSCRIBED_MS)
                        ssdp.send()
                        first.await().also { listening.cancel() }
                    }
                }
            answering.join()
            assertEquals("http://192.168.1.20:1400/xml/device_description.xml", heard)
            assertContains(asked, "ST: urn:schemas-upnp-org:device:MediaRenderer:1")
            assertContains(asked, "MAN: \"ssdp:discover\"")
        }
    }

    @Test
    fun `only an answer's LOCATION is read, and only as a URL`() {
        assertEquals("http://h:1400/d.xml", locationOf("HTTP/1.1 200 OK\r\nlocation:  http://h:1400/d.xml \r\n\r\n"))
        assertNull(locationOf("HTTP/1.1 200 OK\r\nST: x\r\n"))
        assertNull(locationOf("HTTP/1.1 200 OK\r\nLOCATION: file:///etc/passwd\r\n"))
    }

    @Test
    fun `a speaker is described from its answer, and what is not one is left out`() {
        server.dispatcher =
            object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse =
                    when (request.path) {
                        "/sonos.xml" -> MockResponse().setBody(SONOS_DESCRIPTION)
                        "/tv.xml" -> MockResponse().setBody(TV_DESCRIPTION)
                        "/printer.xml" -> MockResponse().setBody(PRINTER)
                        else -> MockResponse().setResponseCode(404)
                    }
            }
        val described =
            runBlocking {
                listOf("sonos.xml", "tv.xml", "printer.xml", "gone.xml")
                    .associateWith { describeSpeaker(http, server.url("/$it").toString())?.name }
            }
        assertEquals(
            mapOf("sonos.xml" to "Kitchen", "tv.xml" to "Living Room TV", "printer.xml" to null, "gone.xml" to null),
            described,
        )
        assertNull(runBlocking { describeSpeaker(http, "not a url") })
    }

    @Test
    fun `a Sonos shows as its room, and the rest of a group as nothing`() {
        val tv = speaker("uuid:tv", "Living Room TV", sonos = false)
        val kitchen = speaker("uuid:RINCON_000E58A0B1C201400_MR", "Kitchen")
        val den = speaker("uuid:RINCON_DEN01400_MR", "Den")
        val office = speaker("uuid:RINCON_OFFICE01400_MR", "Office")
        val stranger = speaker("uuid:RINCON_NEW01400_MR", "Garage")
        val groups = parseZoneGroups(TOPOLOGY)
        assertEquals(
            listOf("Garage", "Kitchen", "Living Room TV", "Office + Den"),
            rooms(listOf(tv, kitchen, den, office, stranger), groups).map { it.name },
        )
        // No topology to go on: every speaker is shown as itself.
        assertEquals(5, rooms(listOf(tv, kitchen, den, office, stranger), emptyList()).size)
    }

    private fun speaker(
        id: String,
        name: String,
        sonos: Boolean = true,
    ) = Speaker(
        id = id,
        name = name,
        manufacturer = if (sonos) "Sonos, Inc." else "Samsung",
        model = "",
        avTransport = server.url("/av"),
        renderingControl = null,
        connectionManager = null,
        zoneGroupTopology = if (sonos) server.url("/zgt") else null,
    )
}

private const val ANSWER =
    "HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age = 1800\r\nEXT:\r\n" +
        "LOCATION: http://192.168.1.20:1400/xml/device_description.xml\r\n" +
        "SERVER: Linux UPnP/1.0 Sonos/80.1\r\nST: urn:schemas-upnp-org:device:MediaRenderer:1\r\n\r\n"
private const val PRINTER = "<root><device><deviceType>Printer</deviceType></device></root>"
private const val PACKET_BYTES = 2048
private const val ANSWER_WITHIN_MS = 2000
private const val SUBSCRIBED_MS = 100L

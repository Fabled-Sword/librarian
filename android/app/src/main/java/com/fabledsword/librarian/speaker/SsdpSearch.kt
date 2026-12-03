package com.fabledsword.librarian.speaker

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.IOException
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetSocketAddress
import kotlin.time.Duration.Companion.milliseconds

/**
 * Asks the network who will play: an SSDP M-SEARCH for MediaRenderers, sent
 * from one socket that stays open, so every answer is heard whenever it
 * comes, a slow speaker's included. Each answer's description URL arrives
 * on [answers].
 *
 * Only searching, never listening for announcements. Answers to a search
 * come back to the socket that sent it; hearing a speaker announce itself
 * would mean holding port 1900, which another app may have. The answers are
 * sent to this phone alone, so no multicast lock is needed to hear them:
 * the caller holds one while the search goes out.
 */
internal class SsdpSearch(
    private val scope: CoroutineScope,
    private val target: InetSocketAddress = SSDP_GROUP,
) {
    private val heard = MutableSharedFlow<String>(extraBufferCapacity = ANSWERS_BUFFERED)
    private var socket: DatagramSocket? = null

    /** The LOCATION of each answer, as it is heard. */
    val answers: SharedFlow<String> = heard.asSharedFlow()

    /**
     * Sends the search, twice, since a datagram may be lost. The socket is
     * opened the first time, and again when the one it had stops working, as
     * it does when the phone changes network.
     *
     * @throws IOException when there is no network to send it on.
     */
    suspend fun send() =
        withContext(Dispatchers.IO) {
            val payload = mSearch().toByteArray(Charsets.UTF_8)
            repeat(SENDS) { attempt ->
                if (attempt > 0) delay(RESEND_AFTER)
                val open = open()
                try {
                    open.send(DatagramPacket(payload, payload.size, target))
                } catch (failed: IOException) {
                    close(open)
                    throw failed
                }
            }
        }

    @Synchronized
    private fun open(): DatagramSocket =
        socket ?: DatagramSocket(0).also { opened ->
            socket = opened
            scope.launch(Dispatchers.IO) { listen(opened) }
        }

    @Synchronized
    private fun close(which: DatagramSocket) {
        which.close()
        if (socket === which) socket = null
    }

    /** Every answer on [on], until it is closed. */
    private fun listen(on: DatagramSocket) {
        val buffer = ByteArray(PACKET_BYTES)
        while (!on.isClosed) {
            receive(on, buffer)?.let(::locationOf)?.let { heard.tryEmit(it) }
        }
    }

    /**
     * The next datagram on [on] as text. A socket that fails is closed, so
     * the next search opens another rather than this one being asked again.
     */
    private fun receive(
        on: DatagramSocket,
        buffer: ByteArray,
    ): String? {
        val packet = DatagramPacket(buffer, buffer.size)
        return try {
            on.receive(packet)
            String(packet.data, 0, packet.length, Charsets.UTF_8)
        } catch (_: IOException) {
            close(on)
            null
        }
    }
}

internal fun mSearch(): String =
    "M-SEARCH * HTTP/1.1\r\n" +
        "HOST: 239.255.255.250:$SSDP_PORT\r\n" +
        "MAN: \"ssdp:discover\"\r\n" +
        "MX: $MX_SECONDS\r\n" +
        "ST: urn:schemas-upnp-org:device:MediaRenderer:1\r\n" +
        "\r\n"

/** The LOCATION of an SSDP answer, or null when it is not one. */
internal fun locationOf(raw: String): String? =
    raw
        .lineSequence()
        .drop(1)
        .map { it.trim() }
        .firstOrNull { it.startsWith("LOCATION:", ignoreCase = true) }
        ?.substringAfter(':')
        ?.trim()
        ?.takeIf { it.startsWith("http://", ignoreCase = true) || it.startsWith("https://", ignoreCase = true) }

private const val SSDP_PORT = 1900
private const val MX_SECONDS = 2
private const val SENDS = 2
private const val PACKET_BYTES = 4096
private const val ANSWERS_BUFFERED = 64
private val SSDP_GROUP = InetSocketAddress("239.255.255.250", SSDP_PORT)
private val RESEND_AFTER = 500.milliseconds

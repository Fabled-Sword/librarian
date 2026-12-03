package com.fabledsword.librarian.speaker

import com.fabledsword.librarian.api.CastLinks
import com.fabledsword.librarian.api.CastPart
import com.fabledsword.librarian.api.CastTrack
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import java.util.Locale
import kotlin.test.assertContains
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertTrue

class CastTest {
    private val server = MockWebServer()
    private val renderer = FakeRenderer()
    private val soap = SoapClient(speakerHttpClient())

    init {
        server.dispatcher = renderer
    }

    @AfterEach
    fun stop() = server.shutdown()

    @Test
    fun `book time and speaker time are one translation, at any speed`() {
        val plan = Plan.of(LINKS_AT_2X)
        // The second file's second part: 3 h into a 4 h file, played at 2x.
        assertEquals(2 to 0.0, plan.placeOf(3600.0 + 10800.0))
        assertEquals(2 to 900.0, plan.placeOf(3600.0 + 10800.0 + 1800.0))
        assertEquals(3600.0 + 10800.0 + 1800.0, plan.bookSecondsAt(2, 900.0))
        // A speaker that overruns a stretch is still in it, not past it.
        assertEquals(3600.0, plan.bookSecondsAt(0, 99_999.0))
        val reEscaped = LINKS_AT_2X.tracks[1].parts[0].url
        assertEquals(1, plan.indexOf(reEscaped.replace("&", "&amp;")))
        assertEquals(null, plan.indexOf("http://elsewhere/x.mp3"))
    }

    @Test
    fun `a Sonos is given the book as its queue, and told where in it to start`() {
        val cast = casting(sonos(), LINKS_AT_2X)
        runBlocking { cast.load(3600.0 + 10800.0 + 1800.0) }
        val verbs = renderer.calls.map { it.first }
        assertEquals(
            listOf("Stop", "RemoveAllTracksFromQueue", "AddURIToQueue", "SetAVTransportURI", "Seek", "Play", "Seek"),
            verbs,
        )
        // The queue starts at the stretch being played; earlier ones are not sent.
        assertContains(renderer.calls[2].second, "f=10800.000")
        assertContains(renderer.calls[3].second, "x-rincon-queue:RINCON_000E58A0B1C201400#0")
        assertContains(renderer.calls[6].second, "<Unit>REL_TIME</Unit><Target>0:15:00</Target>")
    }

    @Test
    fun `any other renderer is given one stretch and told the next, and moved on when it stops at the end`() {
        val cast = casting(tv(), LINKS_AT_1X)
        runBlocking { cast.load(0.0) }
        assertEquals(listOf("SetAVTransportURI", "SetNextAVTransportURI", "Play"), renderer.calls.map { it.first })
        renderer.calls.clear()

        // It plays the first file to its end and stops, not having taken the next.
        renderer.state = "PLAYING"
        renderer.uri = LINKS_AT_1X.tracks[0].parts[0].url
        renderer.rel = "0:59:58"
        assertTrue(runBlocking { cast.poll() }.playing)
        renderer.state = "STOPPED"
        renderer.rel = "0:00:00"
        val seen = runBlocking { cast.poll() }
        assertTrue(seen.playing, "moved on, not stopped")
        assertEquals(1, cast.index)
        val handed = renderer.calls.single { it.first == "SetAVTransportURI" }
        assertContains(handed.second, "Part%202")
        assertEquals("Play", renderer.calls.last().first)
    }

    @Test
    fun `a pause pressed on the speaker is the reader's, and is not fought`() {
        val cast = casting(tv(), LINKS_AT_1X)
        runBlocking { cast.load(0.0) }
        renderer.calls.clear()
        renderer.state = "PLAYING"
        renderer.uri = LINKS_AT_1X.tracks[0].parts[0].url
        renderer.rel = "0:20:00"
        runBlocking { cast.poll() }
        renderer.state = "PAUSED_PLAYBACK"
        assertFalse(runBlocking { cast.poll() }.playing)
        // Paused, then stopped from the speaker: still nothing to start again.
        renderer.state = "STOPPED"
        renderer.rel = "0:00:00"
        repeat(STALL_LOOK) { assertFalse(runBlocking { cast.poll() }.playing) }
        assertEquals(1200.0, runBlocking { cast.poll() }.seconds)
        assertTrue(renderer.calls.isEmpty(), "nothing sent: ${renderer.calls.map { it.first }}")
    }

    @Test
    fun `a stream that dies partway is started again where it was heard, and given up on after a few tries`() {
        val cast = casting(tv(), LINKS_AT_1X)
        runBlocking { cast.load(0.0) }
        renderer.state = "PLAYING"
        renderer.uri = LINKS_AT_1X.tracks[0].parts[0].url
        renderer.rel = "0:20:00"
        runBlocking { cast.poll() }
        renderer.calls.clear()
        renderer.state = "STOPPED"
        renderer.rel = "0:00:00"

        // One stopped reading is a Sonos between queue items, not a fault.
        assertTrue(runBlocking { cast.poll() }.playing)
        assertTrue(renderer.calls.isEmpty())
        runBlocking { cast.poll() }
        runBlocking { cast.poll() }
        val restarted = renderer.calls.map { it.first }
        assertEquals(listOf("SetAVTransportURI", "SetNextAVTransportURI", "Play", "Seek"), restarted)
        assertContains(renderer.calls.last().second, "<Target>0:20:00</Target>")

        // It keeps stopping: two more tries, then it is let be, and said.
        repeat(2 * STALL_LOOK) { assertFalse(runBlocking { cast.poll() }.stalled) }
        val seen = runBlocking { cast.poll() }
        assertTrue(seen.stalled)
        assertFalse(seen.playing)
        assertEquals(1200.0, seen.seconds)
        assertEquals(3, renderer.calls.count { it.first == "Play" })
    }

    @Test
    fun `a speaker that says no time yet is not taken to be at the start`() {
        val cast = casting(sonos(), LINKS_AT_1X)
        runBlocking { cast.load(1800.0) }
        renderer.calls.clear()
        renderer.uri = LINKS_AT_1X.tracks[0].parts[0].url

        // Opening the file, then playing before the seek lands: both say 0:00.
        renderer.state = "TRANSITIONING"
        assertEquals(1800.0, runBlocking { cast.poll() }.seconds)
        renderer.state = "PLAYING"
        assertEquals(1800.0, runBlocking { cast.poll() }.seconds)

        // It never got there and stopped: it is started again at the place, not the start.
        renderer.state = "STOPPED"
        repeat(STALL_LOOK) { assertEquals(1800.0, runBlocking { cast.poll() }.seconds) }
        assertContains(renderer.calls.last().second, "<Unit>REL_TIME</Unit><Target>0:30:00</Target>")

        // Once it says a time, its time is the place.
        renderer.state = "PLAYING"
        renderer.rel = "0:30:02"
        assertEquals(1802.0, runBlocking { cast.poll() }.seconds)
    }

    @Test
    fun `a Sonos already playing this book is taken up as it is, with nothing reloaded`() {
        // Links made earlier: another signature and expiry, the same book, reader and speed.
        val now = LINKS_AT_2X.tracks[1].parts[1]
        val earlier = now.url.replace("exp=1&t=abc", "exp=7&t=older")
        renderer.state = "PLAYING"
        renderer.uri = earlier
        renderer.track = 2
        renderer.rel = "0:10:00"
        renderer.media = "x-rincon-queue:RINCON_000E58A0B1C201400#0"
        val cast = casting(sonos(), LINKS_AT_2X)
        assertTrue(runBlocking { cast.adopt() })
        assertEquals(2, cast.index)
        assertEquals(3600.0 + 10800.0 + 1200.0, cast.seconds)
        assertTrue(renderer.calls.isEmpty(), "nothing sent: ${renderer.calls.map { it.first }}")

        // The same book at another speed is not the same stretch, and is loaded afresh.
        renderer.uri = earlier.replace("s=2.0", "s=1.5")
        val other = casting(sonos(), LINKS_AT_2X)
        assertFalse(runBlocking { other.adopt() })
    }

    @Test
    fun `a renderer that took the next stretch is followed onto it`() {
        val cast = casting(tv(), LINKS_AT_1X)
        runBlocking { cast.load(0.0) }
        renderer.calls.clear()
        renderer.state = "PLAYING"
        renderer.uri = LINKS_AT_1X.tracks[1].parts[0].url
        renderer.rel = "0:00:05"
        val seen = runBlocking { cast.poll() }
        assertEquals(1, cast.index)
        assertEquals(3605.0, seen.seconds)
        // Nothing after the last file to offer.
        assertFalse(renderer.calls.any { it.first == "SetNextAVTransportURI" })
    }

    /** A cast of [links] to [speaker], driving the fake renderer. */
    private fun casting(
        speaker: Speaker,
        links: CastLinks,
    ) = Cast(speaker, Plan.of(links), AvTransport(soap, server.url("/av")), ::itemOf)

    private fun sonos() = parseSpeakerAt(SONOS_DESCRIPTION)

    private fun tv() = parseSpeakerAt(TV_DESCRIPTION)

    private fun parseSpeakerAt(xml: String) = assertNotNull(parseSpeaker(xml, server.url("/description.xml")))

    private fun itemOf(index: Int) = SpeakerItem("Part ${index + 1}", "The Book", "An Author")

    /** A renderer: answers every action, keeps what it was asked, and says what it is told to. */
    private class FakeRenderer : Dispatcher() {
        val calls = mutableListOf<Pair<String, String>>()
        var state = "STOPPED"
        var uri = ""
        var rel = "0:00:00"
        var track = 1
        var media = ""

        override fun dispatch(request: RecordedRequest): MockResponse {
            val action =
                request
                    .getHeader("SOAPACTION")
                    .orEmpty()
                    .substringAfter('#')
                    .trim('"')
            val body = request.body.readUtf8()
            if (!action.startsWith("Get")) calls += action to body
            val args =
                when (action) {
                    "GetTransportInfo" ->
                        "<CurrentTransportState>$state</CurrentTransportState>" +
                            "<CurrentTransportStatus>OK</CurrentTransportStatus>"
                    "GetPositionInfo" ->
                        "<Track>$track</Track><TrackURI>${xmlEscape(uri)}</TrackURI><RelTime>$rel</RelTime>"
                    "GetMediaInfo" -> "<NrTracks>8</NrTracks><CurrentURI>${xmlEscape(media)}</CurrentURI>"
                    else -> ""
                }
            return MockResponse().setBody(response(action, args))
        }
    }
}

private fun part(
    name: String,
    from: Double,
    seconds: Double,
    speed: Double,
): CastPart {
    val rendered = speed != 1.0
    val ext = if (rendered) "wav" else "mp3"
    val stretch = if (rendered) String.format(Locale.ROOT, "&f=%.3f", from) else ""
    return CastPart(
        url = "http://lib.local/api/cast/$name.$ext?u=u1&s=$speed&exp=1&t=abc$stretch",
        mime = if (rendered) "audio/wav" else "audio/mpeg",
        rendered = rendered,
        from = from,
        seconds = seconds,
        renderedSeconds = seconds / speed,
    )
}

/** Polls a stop must hold for before it is taken for a stream that died. */
private const val STALL_LOOK = 3

/** An hour's file, then a four-hour one in two parts, at 2x. */
private val LINKS_AT_2X =
    CastLinks(
        speed = "2",
        tracks =
            listOf(
                CastTrack("f1", 0.0, listOf(part("f1", 0.0, 3600.0, 2.0))),
                CastTrack("f2", 3600.0, listOf(part("f2", 0.0, 10800.0, 2.0), part("f2", 10800.0, 3600.0, 2.0))),
            ),
    )

/** Two hour-long files, sent as they are. */
private val LINKS_AT_1X =
    CastLinks(
        speed = "1",
        tracks =
            listOf(
                CastTrack("f1", 0.0, listOf(part("Part%201", 0.0, 3600.0, 1.0))),
                CastTrack("f2", 3600.0, listOf(part("Part%202", 0.0, 3600.0, 1.0))),
            ),
    )

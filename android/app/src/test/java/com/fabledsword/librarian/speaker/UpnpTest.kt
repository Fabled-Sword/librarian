package com.fabledsword.librarian.speaker

import kotlinx.coroutines.runBlocking
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import kotlin.test.assertContains
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

class UpnpTest {
    private val server = MockWebServer()
    private val soap = SoapClient(speakerHttpClient())

    @AfterEach
    fun stop() = server.shutdown()

    @Test
    fun `a Sonos is its room, with its renderer's controls and the house's topology`() {
        val location = "http://192.168.1.20:1400/xml/device_description.xml".toHttpUrl()
        val s = assertNotNull(parseSpeaker(SONOS_DESCRIPTION, location))
        assertEquals("Kitchen", s.name)
        assertEquals("http://192.168.1.20:1400/MediaRenderer/AVTransport/Control", s.avTransport.toString())
        assertEquals("http://192.168.1.20:1400/MediaRenderer/RenderingControl/Control", s.renderingControl.toString())
        // The renderer's own, not its MediaServer's.
        assertEquals("http://192.168.1.20:1400/MediaRenderer/ConnectionManager/Control", s.connectionManager.toString())
        assertEquals("http://192.168.1.20:1400/ZoneGroupTopology/Control", s.zoneGroupTopology.toString())
        assertTrue(s.isSonos)
        assertEquals("RINCON_000E58A0B1C201400", bareUdn(s.id))
    }

    @Test
    fun `a plain renderer is itself, and a device with no AVTransport is no speaker`() {
        val s = assertNotNull(parseSpeaker(TV_DESCRIPTION, "http://192.168.1.30:9197/dmr".toHttpUrl()))
        assertEquals("Living Room TV", s.name)
        assertEquals("http://192.168.1.30:9197/upnp/control/AVTransport1", s.avTransport.toString())
        assertFalse(s.isSonos)
        assertNull(parseSpeaker(TV_DESCRIPTION.replace("AVTransport:1", "Other:1"), "http://h/".toHttpUrl()))
        assertNull(parseSpeaker("not xml", "http://h/".toHttpUrl()))
    }

    @Test
    fun `an action goes as SOAP with its arguments in order, and its answer is read back`() {
        server.enqueue(MockResponse().setBody(response("GetPositionInfo", POSITION_ARGS)))
        val info = runBlocking { AvTransport(soap, server.url("/av")).positionInfo() }
        val sent = server.takeRequest()
        assertEquals("\"urn:schemas-upnp-org:service:AVTransport:1#GetPositionInfo\"", sent.getHeader("SOAPACTION"))
        assertContains(sent.getHeader("Content-Type").orEmpty(), "text/xml")
        assertContains(
            sent.body.readUtf8(),
            "<u:GetPositionInfo xmlns:u=\"urn:schemas-upnp-org:service:AVTransport:1\"><InstanceID>0</InstanceID>",
        )
        assertEquals(PositionInfo(track = 3, trackUri = "http://x/a.mp3", seconds = 754.5, duration = 3600.0), info)
    }

    @Test
    fun `a refusal is a fault with the speaker's code`() {
        server.enqueue(MockResponse().setResponseCode(500).setBody(FAULT_714))
        val fault = assertFailsWith<SoapFault> { runBlocking { AvTransport(soap, server.url("/av")).play() } }
        assertEquals("714", fault.code)
        assertEquals("Illegal MIME-type", fault.description)
        server.enqueue(MockResponse().setResponseCode(503))
        val unreadable = assertFailsWith<SoapFault> { runBlocking { AvTransport(soap, server.url("/av")).play() } }
        assertEquals("HTTP 503", unreadable.code)
    }

    @Test
    fun `a Sonos plays its queue, and a seek is by track or by time`() {
        repeat(3) { server.enqueue(MockResponse().setBody(response("X", ""))) }
        val av = AvTransport(soap, server.url("/av"))
        runBlocking {
            av.playQueueOf("uuid:RINCON_000E58A0B1C201400_MR")
            av.seekToTrack(2)
            av.seek(3725.9)
        }
        assertContains(
            server.takeRequest().body.readUtf8(),
            "<CurrentURI>x-rincon-queue:RINCON_000E58A0B1C201400#0</CurrentURI>",
        )
        assertContains(server.takeRequest().body.readUtf8(), "<Unit>TRACK_NR</Unit><Target>2</Target>")
        assertContains(server.takeRequest().body.readUtf8(), "<Unit>REL_TIME</Unit><Target>1:02:05</Target>")
    }

    @Test
    fun `a stream that died reads apart from a stop`() {
        server.enqueue(MockResponse().setBody(response("GetTransportInfo", TRANSPORT_ERROR)))
        val info = runBlocking { AvTransport(soap, server.url("/av")).transportInfo() }
        assertEquals(TransportInfo(TransportState.STOPPED, ok = false), info)
        assertEquals(TransportState.PAUSED, transportState("PAUSED_PLAYBACK"))
        assertEquals(TransportState.UNKNOWN, transportState("CUSTOM"))
    }

    @Test
    fun `the metadata is what a Sonos keeps, escaped`() {
        val d = didl("http://h/api/cast/f.mp3?u=1&t=2", "audio/mpeg", SpeakerItem("Part 1", "Tom & Jerry", "A <B>"))
        assertContains(d, "xmlns:r=\"urn:schemas-rinconnetworks-com:metadata-1-0/\"")
        assertContains(d, "<desc id=\"cdudn\"")
        assertContains(d, "<res protocolInfo=\"http-get:*:audio/mpeg:*\">http://h/api/cast/f.mp3?u=1&amp;t=2</res>")
        assertContains(d, "<upnp:album>Tom &amp; Jerry</upnp:album>")
        assertContains(d, "<dc:creator>A &lt;B&gt;</dc:creator>")
        assertNotNull(parseXml(d), "the DIDL must itself be XML")
    }

    @Test
    fun `times read and write as UPnP's`() {
        assertEquals("0:00:00", upnpTime(-4.0))
        assertEquals("12:00:01", upnpTime(43201.7))
        assertEquals(43201.25, upnpSeconds("12:00:01.250"))
        assertEquals(0.0, upnpSeconds("NOT_IMPLEMENTED"))
        assertEquals(0.0, upnpSeconds(""))
    }

    @Test
    fun `a sink list is the MIME types taken over HTTP`() {
        val sink =
            "http-get:*:audio/mpeg:*,http-get:*:audio/mp4:DLNA.ORG_PN=AAC,x-rincon-stream:*:*:*," +
                " http-get:*:AUDIO/FLAC:*,http-get:*:audio/mpeg:*"
        assertEquals(listOf("audio/mpeg", "audio/mp4", "audio/flac"), sinkMimes(sink))
        assertEquals(emptyList(), sinkMimes(""))
    }

    @Test
    fun `the house's rooms, escaped or not, each named by its coordinator`() {
        assertEquals(TOPOLOGY_GROUPS, parseZoneGroups(TOPOLOGY).map { it.name to it.coordinator })
        val state = { xml: String ->
            MockResponse().setBody(response("GetZoneGroupState", "<ZoneGroupState>$xml</ZoneGroupState>"))
        }
        server.enqueue(state(xmlEscape(TOPOLOGY)))
        server.enqueue(state(TOPOLOGY))
        val topology = ZoneGroupTopology(soap, server.url("/zgt"))
        val named = { groups: List<SonosGroup> -> groups.map { it.name to it.coordinator } }
        assertEquals(TOPOLOGY_GROUPS, named(runBlocking { topology.groups() }), "escaped")
        assertEquals(TOPOLOGY_GROUPS, named(runBlocking { topology.groups() }), "as elements")
    }

    @Test
    fun `volume is clamped to what UPnP takes`() {
        server.enqueue(MockResponse().setBody(response("SetVolume", "")))
        runBlocking { RenderingControl(soap, server.url("/rc")).setVolume(140) }
        val sent = server.takeRequest().body.readUtf8()
        assertContains(sent, "<Channel>Master</Channel><DesiredVolume>100</DesiredVolume>")
    }

    @Test
    fun `a volume is read as said, and an answer that does not say is not zero`() {
        server.enqueue(MockResponse().setBody(response("GetVolume", "<CurrentVolume>37</CurrentVolume>")))
        server.enqueue(MockResponse().setBody(response("GetVolume", "")))
        val control = RenderingControl(soap, server.url("/rc"))
        assertEquals(37, runBlocking { control.volume() })
        assertNull(runBlocking { control.volume() })
    }

    @Test
    fun `a Sonos moves its whole group, noting the rooms' balance first`() {
        server.enqueue(MockResponse().setBody(response("SnapshotGroupVolume", "")))
        server.enqueue(MockResponse().setBody(response("SetGroupVolume", "")))
        server.enqueue(MockResponse().setBody(response("GetGroupVolume", "<CurrentVolume>40</CurrentVolume>")))
        val control = GroupRenderingControl(soap, server.url("/grc"))
        runBlocking {
            control.beforeMoving()
            control.setVolume(140)
        }
        assertEquals(40, runBlocking { control.volume() })
        val snapshot = server.takeRequest()
        assertEquals(
            "\"urn:schemas-upnp-org:service:GroupRenderingControl:1#SnapshotGroupVolume\"",
            snapshot.getHeader("SOAPACTION"),
        )
        assertContains(server.takeRequest().body.readUtf8(), "<DesiredVolume>100</DesiredVolume>")
    }

    @Test
    fun `a balance that cannot be noted does not stop the volume being set`() {
        server.enqueue(MockResponse().setResponseCode(500).setBody(FAULT_714))
        runBlocking { GroupRenderingControl(soap, server.url("/grc")).beforeMoving() }
        assertEquals(1, server.requestCount)
    }

    @Test
    fun `a Sonos's volume is its group's, and anything else's its own, if it has one`() {
        val sonos = assertNotNull(parseSpeaker(SONOS_DESCRIPTION, "http://192.168.1.20:1400/d.xml".toHttpUrl()))
        assertEquals(
            "http://192.168.1.20:1400/MediaRenderer/GroupRenderingControl/Control",
            sonos.groupRenderingControl.toString(),
        )
        assertTrue(sonos.volumeControl(soap) is GroupRenderingControl)
        val tv = assertNotNull(parseSpeaker(TV_DESCRIPTION, "http://192.168.1.30:9197/dmr".toHttpUrl()))
        assertTrue(tv.copy(renderingControl = "http://h/rc".toHttpUrl()).volumeControl(soap) is RenderingControl)
        assertNull(tv.copy(renderingControl = null).volumeControl(soap))
    }
}

internal fun response(
    action: String,
    args: String,
): String =
    """<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>""" +
        """<u:${action}Response xmlns:u="urn:schemas-upnp-org:service:AVTransport:1">$args</u:${action}Response>""" +
        "</s:Body></s:Envelope>"

private const val POSITION_ARGS =
    "<Track>3</Track><TrackDuration>1:00:00</TrackDuration><TrackMetaData></TrackMetaData>" +
        "<TrackURI>http://x/a.mp3</TrackURI><RelTime>0:12:34.5</RelTime>"

private const val TRANSPORT_ERROR =
    "<CurrentTransportState>STOPPED</CurrentTransportState>" +
        "<CurrentTransportStatus>ERROR_OCCURRED</CurrentTransportStatus><CurrentSpeed>1</CurrentSpeed>"

private const val FAULT_714 =
    """<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><s:Fault>""" +
        "<faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail>" +
        """<UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>714</errorCode>""" +
        "<errorDescription>Illegal MIME-type</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>"

internal const val SONOS_DESCRIPTION = """<?xml version="1.0" encoding="utf-8" ?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
  <specVersion><major>1</major><minor>0</minor></specVersion>
  <device>
    <deviceType>urn:schemas-upnp-org:device:ZonePlayer:1</deviceType>
    <friendlyName>192.168.1.20 - Sonos One - RINCON_000E58A0B1C201400</friendlyName>
    <manufacturer>Sonos, Inc.</manufacturer>
    <modelName>Sonos One</modelName>
    <UDN>uuid:RINCON_000E58A0B1C201400</UDN>
    <roomName>Kitchen</roomName>
    <serviceList>
      <service>
        <serviceType>urn:schemas-upnp-org:service:ZoneGroupTopology:1</serviceType>
        <serviceId>urn:upnp-org:serviceId:ZoneGroupTopology</serviceId>
        <controlURL>/ZoneGroupTopology/Control</controlURL>
      </service>
    </serviceList>
    <deviceList>
      <device>
        <deviceType>urn:schemas-upnp-org:device:MediaServer:1</deviceType>
        <friendlyName>Kitchen - Sonos One Media Server</friendlyName>
        <manufacturer>Sonos, Inc.</manufacturer>
        <UDN>uuid:RINCON_000E58A0B1C201400_MS</UDN>
        <serviceList>
          <service>
            <serviceType>urn:schemas-upnp-org:service:ContentDirectory:1</serviceType>
            <controlURL>/MediaServer/ContentDirectory/Control</controlURL>
          </service>
          <service>
            <serviceType>urn:schemas-upnp-org:service:ConnectionManager:1</serviceType>
            <controlURL>/MediaServer/ConnectionManager/Control</controlURL>
          </service>
        </serviceList>
      </device>
      <device>
        <deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType>
        <friendlyName>Kitchen - Sonos One Media Renderer</friendlyName>
        <manufacturer>Sonos, Inc.</manufacturer>
        <modelName>Sonos One</modelName>
        <UDN>uuid:RINCON_000E58A0B1C201400_MR</UDN>
        <serviceList>
          <service>
            <serviceType>urn:schemas-upnp-org:service:RenderingControl:1</serviceType>
            <controlURL>/MediaRenderer/RenderingControl/Control</controlURL>
          </service>
          <service>
            <serviceType>urn:schemas-upnp-org:service:GroupRenderingControl:1</serviceType>
            <controlURL>/MediaRenderer/GroupRenderingControl/Control</controlURL>
          </service>
          <service>
            <serviceType>urn:schemas-upnp-org:service:ConnectionManager:1</serviceType>
            <controlURL>/MediaRenderer/ConnectionManager/Control</controlURL>
          </service>
          <service>
            <serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType>
            <controlURL>/MediaRenderer/AVTransport/Control</controlURL>
          </service>
        </serviceList>
      </device>
    </deviceList>
  </device>
</root>"""

internal const val TV_DESCRIPTION = """<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
  <device>
    <deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType>
    <friendlyName>Living Room TV (192.168.1.30)</friendlyName>
    <manufacturer>Samsung Electronics</manufacturer>
    <modelName>UE55</modelName>
    <UDN>uuid:0a1b2c3d-tv</UDN>
    <serviceList>
      <service>
        <serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType>
        <controlURL>/upnp/control/AVTransport1</controlURL>
      </service>
      <service>
        <serviceType>urn:schemas-upnp-org:service:ConnectionManager:1</serviceType>
        <controlURL>/upnp/control/ConnectionManager1</controlURL>
      </service>
    </serviceList>
  </device>
</root>"""

/** Kitchen alone, and the Den (with its pair's second) grouped with the Office. */
internal val TOPOLOGY =
    "<ZoneGroupState><ZoneGroups>" +
        group(
            "RINCON_000E58A0B1C201400",
            member("RINCON_000E58A0B1C201400", "20", "Kitchen"),
        ) +
        group(
            "RINCON_OFFICE01400",
            member("RINCON_DEN01400", "21", "Den"),
            member("RINCON_DENPAIR01400", "22", "Den", """ Invisible="1""""),
            member("RINCON_OFFICE01400", "23", "Office"),
        ) +
        "</ZoneGroups></ZoneGroupState>"

private fun group(
    coordinator: String,
    vararg members: String,
) = """<ZoneGroup Coordinator="$coordinator" ID="$coordinator:1">${members.joinToString("")}</ZoneGroup>"""

private fun member(
    udn: String,
    host: String,
    room: String,
    extra: String = "",
) = """<ZoneGroupMember UUID="$udn" Location="http://192.168.1.$host:1400/xml/device_description.xml" """ +
    """ZoneName="$room"$extra/>"""

private val TOPOLOGY_GROUPS = listOf("Kitchen" to "RINCON_000E58A0B1C201400", "Office + Den" to "RINCON_OFFICE01400")

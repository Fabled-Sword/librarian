package com.fabledsword.librarian.speaker

import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import org.w3c.dom.Element

/**
 * A speaker the phone can hand a book to: a UPnP MediaRenderer, from the
 * description its SSDP answer pointed at. Without an AVTransport there is
 * nothing to tell it to play, so such a device is not one.
 */
data class Speaker(
    /** The device's UDN, `uuid:RINCON_…` on a Sonos. */
    val id: String,
    /** As a person reads it: the room, for a Sonos. */
    val name: String,
    val manufacturer: String,
    val model: String,
    val avTransport: HttpUrl,
    val renderingControl: HttpUrl?,
    val connectionManager: HttpUrl?,
    /** Present on a Sonos only: how its rooms are grouped. */
    val zoneGroupTopology: HttpUrl?,
    /** Present on a Sonos only: the volume of its whole group. */
    val groupRenderingControl: HttpUrl? = null,
) {
    /**
     * A Sonos plays a queue of its own, which is how a book of many files goes
     * to it; anything else is handed one file at a time.
     */
    val isSonos: Boolean get() = zoneGroupTopology != null || manufacturer.contains(SONOS, ignoreCase = true)
}

/**
 * The speaker a device description describes, or null when it is not one.
 * Control URLs are resolved against [location], where most renderers give a
 * path. Services are looked for in every embedded device, because a Sonos
 * puts its MediaRenderer inside its root device.
 */
fun parseSpeaker(
    xml: String,
    location: HttpUrl,
): Speaker? {
    val doc = parseXml(xml) ?: return null
    val devices = doc.descendants("device")
    val renderer = devices.firstOrNull { it.childText("deviceType").contains(MEDIA_RENDERER) } ?: devices.firstOrNull()
    // Every device's services, then the renderer's own over them: a Sonos's
    // MediaServer has a ConnectionManager too, and it is not the one to ask.
    val own = renderer?.child("serviceList")?.descendants("service").orEmpty()
    val controls = (doc.descendants("service") + own).associate { it.controlOf(location) }
    val avTransport = controls[AV_TRANSPORT]
    return if (renderer == null || avTransport == null) {
        null
    } else {
        val manufacturer = renderer.childText("manufacturer")
        Speaker(
            id = renderer.childText("UDN"),
            name = displayName(renderer.childText("friendlyName"), manufacturer),
            manufacturer = manufacturer,
            model = renderer.childText("modelName"),
            avTransport = avTransport,
            renderingControl = controls[RENDERING_CONTROL],
            connectionManager = controls[CONNECTION_MANAGER],
            zoneGroupTopology = controls[ZONE_GROUP_TOPOLOGY],
            groupRenderingControl = controls[GROUP_RENDERING_CONTROL],
        )
    }
}

private fun Element.controlOf(location: HttpUrl): Pair<String, HttpUrl?> {
    val path = childText("controlURL")
    return childText("serviceType").substringBeforeLast(':') to
        path.takeIf { it.isNotBlank() }?.let { it.toHttpUrlOrNull() ?: location.resolve(it) }
}

/**
 * A device's name as a person reads it. A Sonos says "Kitchen - Sonos One -
 * RINCON_…", of which the room is the name; other renderers often end theirs
 * with "(192.168.1.20)". Neither is worth showing.
 */
internal fun displayName(
    friendly: String,
    manufacturer: String,
): String {
    val trimmed = friendly.trim()
    val room = if (manufacturer.contains(SONOS, ignoreCase = true)) trimmed.substringBefore(" - ") else trimmed
    return room.replace(IP_SUFFIX, "").trim().ifBlank { "Network speaker" }
}

/**
 * A UDN reduced to the speaker it names. A description's UDN starts
 * `uuid:`; a Sonos's MediaRenderer and MediaServer add `_MR` and `_MS`; the
 * Sonos topology uses neither. Compare UDNs only in this form.
 */
fun bareUdn(udn: String): String =
    udn
        .removePrefix("uuid:")
        .removeSuffix("_MR")
        .removeSuffix("_MS")

private const val SONOS = "Sonos"
private const val MEDIA_RENDERER = "MediaRenderer"
private const val AV_TRANSPORT = "urn:schemas-upnp-org:service:AVTransport"
private const val RENDERING_CONTROL = "urn:schemas-upnp-org:service:RenderingControl"
private const val GROUP_RENDERING_CONTROL = "urn:schemas-upnp-org:service:GroupRenderingControl"
private const val CONNECTION_MANAGER = "urn:schemas-upnp-org:service:ConnectionManager"
private const val ZONE_GROUP_TOPOLOGY = "urn:schemas-upnp-org:service:ZoneGroupTopology"
private val IP_SUFFIX = Regex("""\s*\(\d+\.\d+\.\d+\.\d+\)$""")

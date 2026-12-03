package com.fabledsword.librarian.speaker

import okhttp3.HttpUrl
import java.io.IOException

/** The top of a speaker's volume: UPnP's is 0 to 100. */
internal const val MAX_VOLUME = 100

/** How loud a speaker is playing, 0 to [MAX_VOLUME], and the way to change it. */
interface VolumeControl {
    /** The volume now, or null when the speaker's answer does not say. */
    suspend fun volume(): Int?

    suspend fun setVolume(volume: Int)

    /** Called before a run of changes, however many follow. */
    suspend fun beforeMoving() = Unit
}

/** The way to a speaker's volume: a Sonos room's whole group, or a renderer's own; null when it offers neither. */
internal fun Speaker.volumeControl(soap: SoapClient): VolumeControl? {
    val group = groupRenderingControl?.takeIf { isSonos }
    return when {
        group != null -> GroupRenderingControl(soap, group)
        renderingControl != null -> RenderingControl(soap, renderingControl)
        else -> null
    }
}

/** A speaker's volume on its Master channel. */
class RenderingControl(
    private val soap: SoapClient,
    private val control: HttpUrl,
) : VolumeControl {
    override suspend fun volume(): Int? =
        soap
            .call(control, SERVICE, "GetVolume", linkedMapOf("InstanceID" to "0", "Channel" to "Master"))
            .heardVolume()

    override suspend fun setVolume(volume: Int) {
        soap.call(
            control,
            SERVICE,
            "SetVolume",
            linkedMapOf(
                "InstanceID" to "0",
                "Channel" to "Master",
                "DesiredVolume" to volume.coerceIn(0, MAX_VOLUME).toString(),
            ),
        )
    }

    private companion object {
        const val SERVICE = "urn:schemas-upnp-org:service:RenderingControl:1"
    }
}

/**
 * The volume of everything a Sonos coordinator is playing to. RenderingControl
 * on a coordinator moves that one room and leaves the others in its group where
 * they were; this moves them together, keeping how they stand to each other.
 */
class GroupRenderingControl(
    private val soap: SoapClient,
    private val control: HttpUrl,
) : VolumeControl {
    override suspend fun volume(): Int? =
        soap
            .call(control, SERVICE, "GetGroupVolume", linkedMapOf("InstanceID" to "0"))
            .heardVolume()

    override suspend fun setVolume(volume: Int) {
        soap.call(
            control,
            SERVICE,
            "SetGroupVolume",
            linkedMapOf(
                "InstanceID" to "0",
                "DesiredVolume" to volume.coerceIn(0, MAX_VOLUME).toString(),
            ),
        )
    }

    /** The rooms' balance as it stands now, set in the Sonos app or anywhere else, is the one the group keeps. */
    override suspend fun beforeMoving() {
        try {
            soap.call(control, SERVICE, "SnapshotGroupVolume", linkedMapOf("InstanceID" to "0"))
        } catch (_: IOException) {
            // The volume can still be set; the rooms keep the balance last noted instead.
        }
    }

    private companion object {
        const val SERVICE = "urn:schemas-upnp-org:service:GroupRenderingControl:1"
    }
}

private fun Map<String, String>.heardVolume(): Int? = this["CurrentVolume"]?.toIntOrNull()?.coerceIn(0, MAX_VOLUME)

/**
 * What a speaker says it will play, which decides for the server whether a
 * file goes as it is or is rendered (`accepts` on /api/cast/links).
 */
class ConnectionManager(
    private val soap: SoapClient,
    private val control: HttpUrl,
) {
    suspend fun accepts(): List<String> = sinkMimes(soap.call(control, SERVICE, "GetProtocolInfo")["Sink"].orEmpty())

    private companion object {
        const val SERVICE = "urn:schemas-upnp-org:service:ConnectionManager:1"
    }
}

/**
 * The MIME types of a Sink protocol list, `http-get:*:audio/mpeg:*,…`:
 * those it takes over HTTP, lower-cased, once each.
 */
internal fun sinkMimes(sink: String): List<String> =
    sink
        .split(',')
        .map { it.trim().split(':') }
        .filter { it.size >= PROTOCOL_INFO_PARTS && it[0].equals("http-get", ignoreCase = true) }
        .map { it[2].trim().lowercase() }
        .filter { it.contains('/') }
        .distinct()

private const val PROTOCOL_INFO_PARTS = 3

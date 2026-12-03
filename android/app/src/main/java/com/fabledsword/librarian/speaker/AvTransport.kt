package com.fabledsword.librarian.speaker

import okhttp3.HttpUrl
import java.util.Locale

/**
 * A speaker's AVTransport: what it plays and where it is. Two ways in. A
 * Sonos is given the whole book as a queue of its own (the Sonos verbs
 * below), so it moves from file to file with no phone involved; any other
 * renderer is given one file and told the next, by
 * [setAVTransportURI] and [setNextAVTransportURI]. One method per verb, so
 * the class is as long as the service is.
 */
@Suppress("TooManyFunctions")
class AvTransport(
    private val soap: SoapClient,
    private val control: HttpUrl,
) {
    suspend fun setAVTransportURI(
        uri: String,
        metadata: String,
    ) {
        call("SetAVTransportURI", "CurrentURI" to uri, "CurrentURIMetaData" to metadata)
    }

    /**
     * The file to go to when this one ends. Optional in UPnP; a renderer
     * without it answers 401 or 602, and is then moved on by the poll.
     */
    suspend fun setNextAVTransportURI(
        uri: String,
        metadata: String,
    ) {
        call("SetNextAVTransportURI", "NextURI" to uri, "NextURIMetaData" to metadata)
    }

    /** Sonos: empty the speaker's queue, so the book is all it holds. */
    suspend fun removeAllTracksFromQueue() {
        call("RemoveAllTracksFromQueue")
    }

    /** Sonos: add a file at [position] (1-based) of the queue. */
    suspend fun addURIToQueue(
        uri: String,
        metadata: String,
        position: Int,
    ) {
        call(
            "AddURIToQueue",
            "EnqueuedURI" to uri,
            "EnqueuedURIMetaData" to metadata,
            "DesiredFirstTrackNumberEnqueued" to position.toString(),
            "EnqueueAsNext" to "0",
        )
    }

    /**
     * Sonos: play from the queue rather than from whatever was last put on.
     * [udn] is the speaker's own, bare.
     */
    suspend fun playQueueOf(udn: String) {
        setAVTransportURI("x-rincon-queue:${bareUdn(udn)}#0", "")
    }

    /** Sonos: go to the [track]th (1-based) file of the queue. */
    suspend fun seekToTrack(track: Int) {
        call("Seek", "Unit" to "TRACK_NR", "Target" to track.toString())
    }

    /** Go to [seconds] into the file playing. */
    suspend fun seek(seconds: Double) {
        call("Seek", "Unit" to "REL_TIME", "Target" to upnpTime(seconds))
    }

    suspend fun play() {
        call("Play", "Speed" to "1")
    }

    suspend fun pause() {
        call("Pause")
    }

    suspend fun stop() {
        call("Stop")
    }

    suspend fun positionInfo(): PositionInfo {
        val r = call("GetPositionInfo")
        return PositionInfo(
            track = r["Track"]?.toIntOrNull() ?: 0,
            trackUri = r["TrackURI"].orEmpty(),
            seconds = upnpSeconds(r["RelTime"].orEmpty()),
            duration = upnpSeconds(r["TrackDuration"].orEmpty()),
        )
    }

    suspend fun transportInfo(): TransportInfo {
        val r = call("GetTransportInfo")
        return TransportInfo(
            state = transportState(r["CurrentTransportState"].orEmpty()),
            // The speaker's own verdict, and the only way to tell a stream
            // that died from a stop someone pressed: both read STOPPED. One
            // that does not say is taken to be well.
            ok = r["CurrentTransportStatus"] != "ERROR_OCCURRED",
        )
    }

    suspend fun mediaInfo(): MediaInfo {
        val r = call("GetMediaInfo")
        return MediaInfo(tracks = r["NrTracks"]?.toIntOrNull() ?: 0, currentUri = r["CurrentURI"].orEmpty())
    }

    private suspend fun call(
        action: String,
        vararg args: Pair<String, String>,
    ): Map<String, String> = soap.call(control, SERVICE, action, linkedMapOf("InstanceID" to "0", *args))

    private companion object {
        const val SERVICE = "urn:schemas-upnp-org:service:AVTransport:1"
    }
}

/** Where a speaker is: [track] is 1-based, and 0 when it does not say. */
data class PositionInfo(
    val track: Int,
    val trackUri: String,
    val seconds: Double,
    val duration: Double,
)

/** [tracks] is the speaker's own count of its queue; 0 means it did not say, not that it is empty. */
data class MediaInfo(
    val tracks: Int,
    val currentUri: String,
)

enum class TransportState { PLAYING, PAUSED, STOPPED, TRANSITIONING, NO_MEDIA, UNKNOWN }

data class TransportInfo(
    val state: TransportState,
    val ok: Boolean,
)

internal fun transportState(raw: String): TransportState =
    when (raw) {
        "PLAYING" -> TransportState.PLAYING
        "PAUSED_PLAYBACK" -> TransportState.PAUSED
        "STOPPED" -> TransportState.STOPPED
        "TRANSITIONING" -> TransportState.TRANSITIONING
        "NO_MEDIA_PRESENT" -> TransportState.NO_MEDIA
        else -> TransportState.UNKNOWN
    }

/**
 * What a speaker shows while a file plays. A Sonos refuses empty metadata
 * (1023), and keeps what it is given only with the rincon namespace and the
 * `cdudn` desc; without them it shows the link's query string as the
 * title. musicTrack is the class every renderer plays; a Sonos shows a book
 * under it as it would a song.
 */
fun didl(
    uri: String,
    mime: String,
    item: SpeakerItem,
): String =
    buildString {
        append("<DIDL-Lite xmlns=\"urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/\"")
        append(" xmlns:dc=\"http://purl.org/dc/elements/1.1/\"")
        append(" xmlns:upnp=\"urn:schemas-upnp-org:metadata-1-0/upnp/\"")
        append(" xmlns:r=\"urn:schemas-rinconnetworks-com:metadata-1-0/\">")
        append("<item id=\"-1\" parentID=\"-1\" restricted=\"true\">")
        append("<dc:title>").append(xmlEscape(item.title.ifBlank { "Audiobook" })).append("</dc:title>")
        if (item.author.isNotBlank()) append("<dc:creator>").append(xmlEscape(item.author)).append("</dc:creator>")
        if (item.book.isNotBlank()) append("<upnp:album>").append(xmlEscape(item.book)).append("</upnp:album>")
        append("<upnp:class>object.item.audioItem.musicTrack</upnp:class>")
        append("<res protocolInfo=\"http-get:*:").append(xmlEscape(mime)).append(":*\">")
        append(xmlEscape(uri)).append("</res>")
        append("<desc id=\"cdudn\" nameSpace=\"urn:schemas-rinconnetworks-com:metadata-1-0/\">")
        append("RINCON_AssociatedZPUDN</desc>")
        append("</item></DIDL-Lite>")
    }

/** What [didl] says of a file: its own title (a chapter or part), the book's, and who wrote it. */
data class SpeakerItem(
    val title: String,
    val book: String = "",
    val author: String = "",
)

/** UPnP's H:MM:SS, as REL_TIME takes it. */
internal fun upnpTime(seconds: Double): String {
    val total = seconds.coerceAtLeast(0.0).toLong()
    return String.format(
        Locale.ROOT,
        "%d:%02d:%02d",
        total / SECONDS_PER_HOUR,
        total % SECONDS_PER_HOUR / SECONDS_PER_MINUTE,
        total % SECONDS_PER_MINUTE,
    )
}

/**
 * H:MM:SS, with or without a fraction, as seconds; 0 for what is not a time
 * (NOT_IMPLEMENTED, or nothing).
 */
internal fun upnpSeconds(raw: String): Double {
    val parts = raw.trim().split(':')
    if (parts.size != HMS_PARTS) return 0.0
    val h = parts[0].toLongOrNull()
    val m = parts[1].toLongOrNull()
    val s = parts[2].toDoubleOrNull()
    return if (h == null || m == null || s == null) 0.0 else (h * SECONDS_PER_HOUR + m * SECONDS_PER_MINUTE) + s
}

private const val SECONDS_PER_HOUR = 3600L
private const val SECONDS_PER_MINUTE = 60L
private const val HMS_PARTS = 3

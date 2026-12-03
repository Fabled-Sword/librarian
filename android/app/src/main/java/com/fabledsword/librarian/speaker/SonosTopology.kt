package com.fabledsword.librarian.speaker

import okhttp3.HttpUrl

/**
 * A Sonos room as a person picks it: a group of speakers playing as one,
 * of which the [coordinator] is the one told what to play. A stereo pair, a
 * sub or surrounds are members of their room, not rooms.
 */
data class SonosGroup(
    val coordinator: String,
    val name: String,
    val members: List<SonosMember>,
)

data class SonosMember(
    /** Bare, `RINCON_…`, as [bareUdn] gives it. */
    val udn: String,
    val room: String,
    /** The member's device description; a Sonos's own answer is the way to its address. */
    val location: String,
    /** A sub, a surround, or the second of a pair: never shown on its own. */
    val invisible: Boolean,
)

/**
 * The groups of a GetZoneGroupState document, coordinator first in each.
 * A group of several rooms is named by them all, "Kitchen + Den".
 */
fun parseZoneGroups(xml: String): List<SonosGroup> =
    parseXml(xml)?.descendants("ZoneGroup").orEmpty().mapNotNull { group ->
        val coordinator = bareUdn(group.getAttribute("Coordinator"))
        val members =
            group.descendants("ZoneGroupMember").map {
                SonosMember(
                    udn = bareUdn(it.getAttribute("UUID")),
                    room = it.getAttribute("ZoneName"),
                    location = it.getAttribute("Location"),
                    invisible = it.getAttribute("Invisible") == "1",
                )
            }
        val lead = members.firstOrNull { it.udn == coordinator } ?: return@mapNotNull null
        val rooms = (listOf(lead.room) + members.map { it.room }).filter { it.isNotBlank() }.distinct()
        SonosGroup(coordinator, rooms.joinToString(" + "), listOf(lead) + (members - lead))
    }

/** A Sonos's ZoneGroupTopology: how the house's speakers are grouped now. */
class ZoneGroupTopology(
    private val soap: SoapClient,
    private val control: HttpUrl,
) {
    suspend fun groups(): List<SonosGroup> =
        parseZoneGroups(soap.call(control, SERVICE, "GetZoneGroupState")["ZoneGroupState"].orEmpty())

    private companion object {
        const val SERVICE = "urn:schemas-upnp-org:service:ZoneGroupTopology:1"
    }
}

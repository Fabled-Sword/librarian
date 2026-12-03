package com.fabledsword.librarian.speaker

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.OkHttpClient
import okhttp3.Request

/**
 * The speaker whose description is at [location], or null when it does not
 * answer, or answers with something that is not a renderer.
 */
internal suspend fun describeSpeaker(
    http: OkHttpClient,
    location: String,
): Speaker? {
    val url = location.toHttpUrlOrNull() ?: return null
    val body =
        runCatching {
            withContext(Dispatchers.IO) {
                http.newCall(Request.Builder().url(url).build()).execute().use { r ->
                    if (r.isSuccessful) r.body?.string() else null
                }
            }
        }.getOrNull()
    return body?.let { parseSpeaker(it, url) }
}

/**
 * Speakers as a person picks them. Sonos speakers become their rooms, as
 * [groups] has them: only a group's coordinator is shown, by the group's
 * name, and the rest of a group, a pair's second, a sub, are not. Any other
 * renderer is itself. Sorted by name.
 */
fun rooms(
    speakers: List<Speaker>,
    groups: List<SonosGroup>,
): List<Speaker> {
    val byCoordinator = groups.associateBy { it.coordinator }
    val members = groups.flatMap { g -> g.members.map { it.udn } }.toSet()
    return speakers
        .mapNotNull { s ->
            val udn = bareUdn(s.id)
            when {
                !s.isSonos || groups.isEmpty() -> s
                udn in byCoordinator -> s.copy(name = byCoordinator.getValue(udn).name)
                // A Sonos the topology does not know of yet is shown, not hidden.
                udn !in members -> s
                else -> null
            }
        }.sortedBy { it.name.lowercase() }
}

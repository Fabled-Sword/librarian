package com.fabledsword.librarian.update

import com.fabledsword.librarian.session.Prefs

/**
 * The build the library last told the reader of, and when: on disk, so an
 * app Android reopened does not say the same news again.
 */
class UpdateTold(
    private val prefs: Prefs,
) {
    fun build(): Long = prefs.get(BUILD)?.toLongOrNull() ?: 0L

    fun at(): Long = prefs.get(AT)?.toLongOrNull() ?: 0L

    fun told(
        build: Long,
        at: Long,
    ) = prefs.put(mapOf(BUILD to build.toString(), AT to at.toString()))

    private companion object {
        const val BUILD = "update_told_build"
        const val AT = "update_told_at"
    }
}

/**
 * Whether a build on offer is said again: a build not yet told of is news at
 * once; the same one again a day later, until it is installed. A clock that
 * went backwards says it rather than hiding an update for a day.
 */
internal fun dueToSay(
    build: Long,
    toldBuild: Long,
    toldAt: Long,
    now: Long,
): Boolean {
    val since = now - toldAt
    return build != toldBuild || since < 0 || since >= SAY_AGAIN_AFTER_MS
}

/** What the snackbar says of [news]; its button opens the sheet. */
internal fun toldWords(news: News): String =
    if (news.ready) {
        "Version ${news.offer.version} of the app is downloaded and ready."
    } else {
        "Version ${news.offer.version} of the app is on your server."
    }

/** The snackbar's button: Install when there is nothing left to download. */
internal fun toldAction(news: News): String = if (news.ready) "Install" else "Update"

internal const val SAY_AGAIN_AFTER_MS = 24L * 60 * 60 * 1000

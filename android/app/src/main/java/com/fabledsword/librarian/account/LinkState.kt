package com.fabledsword.librarian.account

import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.DeviceGrant
import com.fabledsword.librarian.api.DevicePoll
import com.fabledsword.librarian.api.HardcoverAccount
import com.fabledsword.librarian.api.HardcoverGoal
import java.net.HttpURLConnection.HTTP_NOT_FOUND
import java.time.Instant
import java.time.LocalDate
import java.time.format.DateTimeFormatter
import java.time.format.DateTimeParseException
import java.time.format.FormatStyle
import java.util.Locale

/**
 * The reader's own Hardcover link, as the web's HardcoverAccount draws it:
 * linked or not, and a sign-in by code under way. What each answer does to
 * it is decided here, apart from the asking, so it can be held to the web's.
 */
data class LinkState(
    val account: HardcoverAccount? = null,
    /** A sign-in under way: the code to enter at Hardcover, and where. */
    val pending: DeviceGrant? = null,
    val busy: Boolean = false,
    val note: String = "",
    val error: String = "",
    /** The link could not be read at all; nothing else on it is drawn. */
    val loadError: String = "",
    /** Their reading goals, once read; empty with [goalsNote] saying why when there are none. */
    val goals: List<HardcoverGoal> = emptyList(),
    val goalsNote: String = "",
)

/** What one answer to "have they entered the code yet" leaves. */
fun LinkState.polled(poll: DevicePoll): LinkState =
    when (poll.state) {
        "pending" -> copy(pending = poll.pending ?: pending, error = "")
        "linked" ->
            copy(
                pending = null,
                account = poll.account ?: account?.copy(linked = true),
                note = "Connected to Hardcover.",
                error = "",
            )
        "denied" -> copy(pending = null, error = "The sign-in was declined on Hardcover.")
        else -> copy(pending = null, error = CODE_RAN_OUT)
    }

/**
 * An ask that failed. The server forgetting the sign-in (404) ends it; anything
 * else is one missed ask, and the next one tries again.
 */
fun LinkState.pollFailed(failure: ApiFailure): LinkState =
    if (failure is ApiFailure.Server && failure.status == HTTP_NOT_FOUND) {
        copy(pending = null)
    } else {
        copy(error = "Could not reach Hardcover. Still trying.")
    }

/**
 * The code has run out on Hardcover's side, so asking again can only be told
 * so. The deadline on the loop: with the server unreachable no answer would
 * ever say "expired", and the asking would go on for as long as the screen
 * was open. A time that will not parse is not a reason to stop.
 */
fun outOfTime(
    grant: DeviceGrant,
    now: Instant,
): Boolean =
    try {
        now.isAfter(Instant.parse(grant.expiresAt).plusSeconds(GRACE_SECONDS))
    } catch (ignored: DateTimeParseException) {
        false
    }

/** Seconds until the next ask: what Hardcover allows, and never under one. */
fun pollSeconds(grant: DeviceGrant?): Long = maxOf(1, grant?.intervalSeconds ?: DEFAULT_POLL_SECONDS).toLong()

/** What the account line says: who it is linked as, or that it needs signing in again. */
fun linkedLine(account: HardcoverAccount): String =
    when {
        !account.linked -> "Not linked. Link your Hardcover account to send your reading there."
        account.state == "relink" -> account.problem.ifEmpty { "Hardcover no longer accepts this link. Link it again." }
        account.username.isNotEmpty() -> "Linked as ${account.username}."
        else -> "Linked."
    }

/** "13 of 30 books — done · until 31 December 2026", the web's goal line. */
fun goalLine(
    goal: HardcoverGoal,
    locale: Locale = Locale.getDefault(),
): String {
    val (one, many) = GOAL_UNITS[goal.metric] ?: (goal.metric to goal.metric)
    val done = if (goal.progress >= goal.goal) " — done" else ""
    val until =
        try {
            LocalDate.parse(goal.endDate).format(DateTimeFormatter.ofLocalizedDate(FormatStyle.LONG).withLocale(locale))
        } catch (ignored: DateTimeParseException) {
            goal.endDate
        }
    val unit = if (goal.goal == 1) one else many
    return "${goal.progress.toInt()} of ${goal.goal} $unit$done · until $until"
}

private val GOAL_UNITS =
    mapOf(
        "book" to ("book" to "books"),
        "page" to ("page" to "pages"),
        "hour" to ("hour" to "hours"),
    )

const val CODE_RAN_OUT = "The code ran out before it was entered. Start again."
private const val GRACE_SECONDS = 30L
private const val DEFAULT_POLL_SECONDS = 5

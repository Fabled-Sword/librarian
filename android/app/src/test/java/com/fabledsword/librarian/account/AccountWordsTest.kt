package com.fabledsword.librarian.account

import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.DeviceGrant
import com.fabledsword.librarian.api.DevicePoll
import com.fabledsword.librarian.api.HardcoverAccount
import com.fabledsword.librarian.api.HardcoverGoal
import com.fabledsword.librarian.ui.moment
import org.junit.jupiter.api.Test
import java.io.IOException
import java.time.Instant
import java.time.ZoneOffset
import java.util.Locale
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class AccountWordsTest {
    private val day: (String) -> String = { it.take(DAY_CHARS) }

    @Test
    fun `a sign-in by code ends on linked, declined or ran out, and waits otherwise`() {
        val waiting = LinkState(account = HardcoverAccount(), pending = GRANT)
        val still = waiting.polled(DevicePoll("pending", pending = GRANT.copy(intervalSeconds = 10)))
        assertEquals(10, still.pending?.intervalSeconds)
        val linked =
            waiting.polled(DevicePoll("linked", account = HardcoverAccount(linked = true, username = "bookworm")))
        assertNull(linked.pending)
        assertEquals("Linked as bookworm.", linkedLine(linked.account!!))
        assertEquals("Connected to Hardcover.", linked.note)
        assertEquals("The sign-in was declined on Hardcover.", waiting.polled(DevicePoll("denied")).error)
        assertEquals(CODE_RAN_OUT, waiting.polled(DevicePoll("expired")).error)
    }

    @Test
    fun `a missed ask keeps waiting, and a forgotten sign-in ends it`() {
        val waiting = LinkState(pending = GRANT)
        val missed = waiting.pollFailed(ApiFailure.Unreachable(IOException("gone")))
        assertEquals(GRANT, missed.pending)
        assertEquals("Could not reach Hardcover. Still trying.", missed.error)
        val forgotten = waiting.pollFailed(ApiFailure.Server(404, "not_found", "No sign-in.", emptyMap(), null))
        assertNull(forgotten.pending)
    }

    @Test
    fun `the asking stops once the code has run out, and never asks faster than once a second`() {
        val expires = Instant.parse(GRANT.expiresAt)
        assertFalse(outOfTime(GRANT, expires))
        assertTrue(outOfTime(GRANT, expires.plusSeconds(MINUTE)))
        assertFalse(outOfTime(GRANT.copy(expiresAt = "soon"), expires.plusSeconds(MINUTE)))
        assertEquals(1, pollSeconds(GRANT.copy(intervalSeconds = 0)))
        assertEquals(5, pollSeconds(null))
    }

    @Test
    fun `a goal says how far, whether it is done, and until when`() {
        val goal = HardcoverGoal(id = 1, goal = 30, metric = "book", progress = 13.0, endDate = "2026-12-31")
        assertEquals("13 of 30 books · until 31 December 2026", goalLine(goal, Locale.UK))
        assertEquals(
            "1 of 1 hour — done · until 31 December 2026",
            goalLine(goal.copy(goal = 1, metric = "hour", progress = 1.4), Locale.UK),
        )
        assertEquals(
            "0 of 5 pages · until someday",
            goalLine(goal.copy(goal = 5, metric = "page", progress = 0.0, endDate = "someday"), Locale.UK),
        )
    }

    @Test
    fun `a moment is said in the reader's zone, and nothing is said for no time`() {
        assertEquals("", moment(null))
        assertEquals("", moment("not a time"))
        val said = moment("2026-10-01T23:30:00Z", ZoneOffset.ofHours(2), Locale.UK)
        assertTrue(said.startsWith("2 Oct 2026"), said)
    }

    private companion object {
        const val DAY_CHARS = 10
        const val MINUTE = 60L
        val GRANT =
            DeviceGrant(
                userCode = "ABCD-1234",
                verificationUri = "https://hardcover.app/link",
                expiresAt = "2026-10-04T04:00:00Z",
                intervalSeconds = 5,
            )
    }
}

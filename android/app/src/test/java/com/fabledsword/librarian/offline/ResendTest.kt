package com.fabledsword.librarian.offline

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class ResendTest {
    @Test
    fun `the wait doubles and stops at the longest`() {
        assertEquals(60_000L, Resend.next(30_000L, Resend.LAST_MS))
        assertEquals(Resend.LAST_MS, Resend.next(Resend.LAST_MS / 2 + 1, Resend.LAST_MS))
        assertEquals(Resend.LAST_MS, Resend.next(Resend.LAST_MS, Resend.LAST_MS))
    }

    @Test
    fun `what the server could take later is tried again, and nothing else is`() {
        for (status in listOf(500, 502, 503, 504, 408, 425, 429)) assertTrue(couldTakeLater(status), "$status")
        for (status in listOf(400, 401, 403, 404, 409, 410, 422)) assertFalse(couldTakeLater(status), "$status")
    }

    @Test
    fun `writes are sent again until they are all taken — a run that throws is one failed try`() {
        var left = 3
        var tries = 0
        val done = CompletableDeferred<Unit>()
        val resend =
            Resend(
                waiting = { left > 0 },
                send = {
                    tries += 1
                    when (tries) {
                        1 -> Unit // the server is still away
                        2 -> error("one bad run")
                        else -> left = 0
                    }
                    if (left == 0) done.complete(Unit)
                },
                first = 5,
                last = 20,
                idle = 60_000,
            )
        runBlocking {
            val loop = launch { resend.run() }
            withTimeout(BOUND_MS) { done.await() }
            loop.cancelAndJoin()
        }
        assertEquals(3, tries)
    }

    @Test
    fun `a network back is tried at once, not after the wait`() {
        var left = true
        var tries = 0
        val first = CompletableDeferred<Unit>()
        val second = CompletableDeferred<Unit>()
        val resend =
            Resend(
                waiting = { left },
                send = {
                    tries += 1
                    if (tries == 1) first.complete(Unit) else second.complete(Unit).also { left = false }
                },
                first = 60_000,
                last = 60_000,
                idle = 60_000,
            )
        runBlocking {
            val loop = launch { resend.run() }
            withTimeout(BOUND_MS) { first.await() }
            resend.kick()
            withTimeout(BOUND_MS) { second.await() }
            loop.cancelAndJoin()
        }
        assertEquals(2, tries)
    }

    private companion object {
        const val BOUND_MS = 5_000L
    }
}

package com.fabledsword.librarian.offline

import com.fabledsword.librarian.api.ApiFailure
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.coroutines.cancellation.CancellationException

/**
 * Sends what is waiting until the server has it all, with backoff. While
 * writes wait it tries again after [first],
 * doubling to [last]; a [kick] — a network back — tries at once and starts
 * the wait over. With nothing waiting it looks again every [idle], so a
 * write kept without a kick is still sent.
 *
 * [send] is one run of [Replay]: it stops at the first write the server
 * could not take, and that write goes first next time.
 */
class Resend(
    private val waiting: () -> Boolean,
    private val send: suspend () -> Unit,
    private val first: Long = FIRST_MS,
    private val last: Long = LAST_MS,
    private val idle: Long = IDLE_MS,
) {
    private val kicks = Channel<Unit>(Channel.CONFLATED)

    /** Something worth trying at once: a network back, a launch. */
    fun kick() {
        kicks.trySend(Unit)
    }

    /** Runs until cancelled. */
    suspend fun run() {
        var wait = first
        while (true) {
            if (waiting()) attempt()
            val pause = if (waiting()) wait else idle
            val kicked = withTimeoutOrNull(pause) { kicks.receive() } != null
            wait = if (kicked || !waiting()) first else next(wait, last)
        }
    }

    // One run that throws is one failed try, not the end of trying.
    private suspend fun attempt() {
        runCatching { send() }.onFailure { if (it is CancellationException) throw it }
    }

    companion object {
        const val FIRST_MS = 30_000L
        const val LAST_MS = 15 * 60_000L
        const val IDLE_MS = 5 * 60_000L

        /** The wait after [wait], doubled, never past [last]. */
        fun next(
            wait: Long,
            last: Long,
        ): Long = minOf(wait * 2, last)
    }
}

/** No server, or one that could not take it now: worth keeping and sending again. */
fun couldTakeLater(failure: ApiFailure): Boolean =
    failure is ApiFailure.Unreachable || (failure is ApiFailure.Server && couldTakeLater(failure.status))

/**
 * The server could not take a write now but may later: it is down or busy,
 * or asked to be asked again. Any other refusal would only be refused again.
 */
fun couldTakeLater(status: Int): Boolean =
    status >= SERVER_ERRORS || status == REQUEST_TIMEOUT || status == TOO_EARLY || status == TOO_MANY_REQUESTS

private const val SERVER_ERRORS = 500
private const val REQUEST_TIMEOUT = 408
private const val TOO_EARLY = 425
private const val TOO_MANY_REQUESTS = 429

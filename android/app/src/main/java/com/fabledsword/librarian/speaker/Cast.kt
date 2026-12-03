package com.fabledsword.librarian.speaker

import kotlinx.coroutines.delay
import kotlin.math.min

/** What the speaker was doing when last asked, in the book's time. */
data class Seen(
    val playing: Boolean,
    val loading: Boolean,
    val seconds: Double,
    /** The book played to its end on the speaker. */
    val ended: Boolean = false,
    /** It stopped partway through and would not start again. */
    val stalled: Boolean = false,
)

/**
 * One book on one speaker, at one speed. A Sonos is given the book as its
 * own queue, a few stretches ahead of where it is, so it goes from file to
 * file by itself; any other renderer is given a stretch and told the next,
 * and is moved on by [poll] when it does not take the hint. A function for
 * each press the reader can send, and for each step that keeps a speaker
 * going between presses.
 */
@Suppress("TooManyFunctions")
internal class Cast(
    val speaker: Speaker,
    val plan: Plan,
    private val av: AvTransport,
    private val item: (Int) -> SpeakerItem,
) {
    /** The stretch playing. */
    var index = 0
        private set

    /** Sonos: the stretch at the head of its queue, and how many follow it there. */
    private var base = 0
    private var queued = 0
    private var heard = 0.0

    /**
     * Whether the speaker has reached the place it was last sent to. Until
     * it says a time past 0:00 it is still opening the link, or the seek has
     * not landed, and its 0:00 is not where the book is.
     */
    private var placed = true

    /**
     * Whether the book is meant to be playing: the reader's last press, or
     * a play or pause pressed on the speaker itself, which is theirs too.
     */
    private var wanted = false

    /** Polls in a row that found it stopped partway through while meant to play. */
    private var stops = 0
    private var restarts = 0
    private var restartsAt = -1

    val seconds: Double get() = plan.bookSecondsAt(index, heard)

    /** Hands the book to the speaker from [bookSeconds], and starts it. */
    suspend fun load(bookSeconds: Double) {
        val (i, into) = plan.placeOf(bookSeconds)
        index = i
        heard = into
        placed = true
        if (speaker.isSonos) queue(i) else one(i)
        av.play()
        wanted = true
        if (into > MIN_SEEK) seekWithin(into)
    }

    /**
     * Takes up what the speaker is already playing, when that is this book,
     * for this reader, at this speed: nothing is reloaded or interrupted,
     * and it goes on from where it is. False when it is playing anything
     * else, or nothing; a book left paused there is older than the phone's.
     */
    suspend fun adopt(): Boolean {
        val transport = av.transportInfo()
        val position = av.positionInfo()
        // A Sonos is followed through its queue, so one playing a single link is not taken up.
        val ownQueue = !speaker.isSonos || av.mediaInfo().currentUri.startsWith(QUEUE_URI)
        val playing = transport.state == TransportState.PLAYING
        val i = plan.indexOf(position.trackUri)?.takeIf { playing && ownQueue } ?: return false
        index = i
        heard = position.seconds
        placed = true
        if (speaker.isSonos) {
            base = (i - (position.track - 1)).coerceIn(0, i)
            queued = i - base + 1
        }
        wanted = true
        return true
    }

    suspend fun play() {
        av.play()
        wanted = true
    }

    /** Paused a second back, as on the phone: playing again overlaps where it stopped rather than leaving a gap. */
    suspend fun pause() {
        av.pause()
        wanted = false
        if (heard > STEP_BACK) {
            heard -= STEP_BACK
            try {
                seekWithin(heard)
            } catch (_: SoapFault) {
                // A speaker that will not seek while paused resumes where it stopped.
            }
        }
    }

    /** To [bookSeconds]: within what the speaker holds when it can, from a fresh start when not. */
    suspend fun seekTo(bookSeconds: Double) {
        val (i, into) = plan.placeOf(bookSeconds)
        when {
            speaker.isSonos && i in base until base + queued -> {
                if (i != index) av.seekToTrack(i - base + 1)
                index = i
                heard = into
                seekWithin(into)
            }
            !speaker.isSonos && i == index -> {
                heard = into
                seekWithin(into)
            }
            else -> load(bookSeconds)
        }
    }

    suspend fun stop() {
        wanted = false
        try {
            av.stop()
        } catch (_: SoapFault) {
            // Already stopped, or never started: either way it is quiet.
        }
    }

    /**
     * Asks the speaker where it is, and keeps it going: the queue topped up,
     * the next stretch handed over, a stream that died started again.
     */
    suspend fun poll(): Seen {
        val transport = av.transportInfo()
        val position = av.positionInfo()
        val state = transport.state
        // A speaker says 0:00 while it opens a link, before a seek lands, and
        // once it has stopped: its time is believed once it is playing where
        // it was sent, and where it stopped is where it was last heard.
        if (position.seconds > 0) placed = true
        if (placed) {
            follow(position)
            if (state == TransportState.PLAYING || position.seconds > 0) heard = position.seconds
        }
        when (state) {
            TransportState.PLAYING -> wanted = true
            TransportState.PAUSED -> wanted = false
            else -> Unit
        }
        val quiet = state == TransportState.STOPPED || state == TransportState.NO_MEDIA || !transport.ok
        return if (wanted && quiet) halted(transport.ok) else running(state)
    }

    private fun running(state: TransportState): Seen {
        stops = 0
        val moving = state == TransportState.PLAYING || state == TransportState.TRANSITIONING
        return Seen(
            playing = moving || (wanted && state == TransportState.UNKNOWN),
            loading = state == TransportState.TRANSITIONING,
            seconds = seconds,
        )
    }

    /** Stopped while meant to play: at the end of a stretch, at the end of the book, or partway through one. */
    private suspend fun halted(ok: Boolean): Seen {
        val finished = ok && heard >= plan.stretches[index].playSeconds - END_SLACK
        return when {
            finished && index == plan.stretches.lastIndex -> {
                wanted = false
                Seen(playing = false, loading = false, seconds = seconds, ended = true)
            }
            finished -> {
                advance()
                Seen(playing = true, loading = true, seconds = seconds)
            }
            else -> stalled()
        }
    }

    /**
     * Stopped partway through, or failed, while meant to play: a stream that
     * died. A pause is never this; a pause is a person. It must hold for a
     * few polls, since a Sonos passes through a stop between queue items,
     * and is then started again where it was last heard — a few times for
     * each stretch, so a file it cannot play is not asked for forever.
     */
    private suspend fun stalled(): Seen {
        stops += 1
        if (restartsAt != index) {
            restartsAt = index
            restarts = 0
        }
        return when {
            restarts >= RESTARTS -> {
                wanted = false
                stops = 0
                Seen(playing = false, loading = false, seconds = seconds, stalled = true)
            }
            stops >= STALL_POLLS -> {
                stops = 0
                restarts += 1
                restart()
                Seen(playing = true, loading = true, seconds = seconds)
            }
            else -> Seen(playing = true, loading = true, seconds = seconds)
        }
    }

    private suspend fun restart() {
        if (speaker.isSonos) av.seekToTrack(index - base + 1) else one(index)
        av.play()
        if (heard > MIN_SEEK) seekWithin(heard)
    }

    /** Which stretch the speaker says it is on, and what it needs next. */
    private suspend fun follow(position: PositionInfo) {
        if (speaker.isSonos) {
            if (position.track > 0) index = (base + position.track - 1).coerceAtMost(plan.stretches.lastIndex)
            if (base + queued - index <= QUEUE_LOW) extend(QUEUE_STEP)
        } else {
            plan.indexOf(position.trackUri)?.takeIf { it != index }?.let {
                index = it
                offerNext(it)
            }
        }
    }

    /**
     * The speaker finished a stretch and stopped: a renderer that was not
     * told the next, or did not take it, or a Sonos whose queue ran short.
     */
    private suspend fun advance() {
        stops = 0
        index += 1
        heard = 0.0
        placed = true
        if (speaker.isSonos) {
            if (index >= base + queued) extend(QUEUE_STEP)
            av.seekToTrack(index - base + 1)
        } else {
            one(index)
        }
        av.play()
    }

    private suspend fun queue(from: Int) {
        stop()
        av.removeAllTracksFromQueue()
        base = from
        queued = 0
        extend(QUEUE_FIRST)
        av.playQueueOf(speaker.id)
        av.seekToTrack(1)
    }

    /** Sonos: the next [n] stretches onto the end of its queue. */
    private suspend fun extend(n: Int) {
        val end = min(plan.stretches.size, base + queued + n)
        for (i in base + queued until end) {
            val s = plan.stretches[i]
            av.addURIToQueue(s.url, didl(s.url, s.mime, item(i)), queued + 1)
            queued += 1
        }
    }

    private suspend fun one(i: Int) {
        val s = plan.stretches[i]
        av.setAVTransportURI(s.url, didl(s.url, s.mime, item(i)))
        offerNext(i)
    }

    /** The stretch after [i], for a renderer that can be told it; one that cannot is moved on by [poll]. */
    private suspend fun offerNext(i: Int) {
        val next = plan.stretches.getOrNull(i + 1) ?: return
        try {
            av.setNextAVTransportURI(next.url, didl(next.url, next.mime, item(i + 1)))
        } catch (_: SoapFault) {
            // Optional in UPnP, and many renderers have not got it.
        }
    }

    /**
     * Into the stretch playing. A speaker still opening the link refuses a
     * seek (701), so it is asked again for a few seconds.
     */
    private suspend fun seekWithin(speakerSeconds: Double) {
        placed = speakerSeconds <= MIN_SEEK
        repeat(SEEK_TRIES) { attempt ->
            try {
                av.seek(speakerSeconds)
                return
            } catch (refused: SoapFault) {
                if (attempt == SEEK_TRIES - 1) throw refused
                delay(SEEK_RETRY_MS)
            }
        }
    }

    private companion object {
        /** Closer to the start than this is the start. */
        const val MIN_SEEK = 1.0
        const val STEP_BACK = 1.0

        /** A stretch whose last seconds were heard before it stopped has ended. */
        const val END_SLACK = 5.0
        const val QUEUE_FIRST = 8
        const val QUEUE_LOW = 3
        const val QUEUE_STEP = 5
        const val SEEK_TRIES = 6
        const val SEEK_RETRY_MS = 500L
        const val STALL_POLLS = 3
        const val RESTARTS = 3
        const val QUEUE_URI = "x-rincon-queue:"
    }
}

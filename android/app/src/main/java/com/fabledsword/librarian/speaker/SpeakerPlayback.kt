package com.fabledsword.librarian.speaker

import android.content.Context
import android.os.SystemClock
import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.CastLinksRequest
import com.fabledsword.librarian.api.PlaybackApi
import com.fabledsword.librarian.api.apiCall
import com.fabledsword.librarian.player.Listening
import com.fabledsword.librarian.player.PositionSaver
import com.fabledsword.librarian.player.Sleep
import com.fabledsword.librarian.player.SleepTimer
import com.fabledsword.librarian.player.sleepDue
import dagger.hilt.android.qualifiers.ApplicationContext
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import java.io.IOException
import javax.inject.Inject
import javax.inject.Singleton

/** A book on a speaker, as the player shows it. */
data class OnSpeaker(
    val speaker: Speaker,
    val speed: Float = 1f,
    val playing: Boolean = false,
    val loading: Boolean = true,
    val seconds: Double = 0.0,
    val problem: String? = null,
    /** How loud it plays, 0 to 100; null until it has said, and always for a speaker with no way to change it. */
    val volume: Int? = null,
)

/** A book the phone took back from a speaker: where it had got to, and why, when the reader did not ask. */
data class Left(
    val editionId: String,
    val seconds: Double,
    val why: String? = null,
)

/**
 * The book playing on a speaker rather than the phone: handed to it, moved
 * from here, asked each second where it is, and its place saved as the
 * phone's own is; the sleep timer stops it as it would the phone. Presses
 * and the asking take turns, so a press never lands between a question and
 * its answer. The phone takes the book back when the speaker stops
 * answering, and when it has sat paused a while. A function for each press,
 * and for each of those.
 */
@Suppress("TooManyFunctions")
@Singleton
class SpeakerPlayback
    @Inject
    constructor(
        @ApplicationContext context: Context,
        private val api: PlaybackApi,
        private val saver: PositionSaver,
        private val sleepTimer: SleepTimer,
    ) {
        private val awake = Awake(context)
        private val soap = SoapClient(speakerHttpClient())
        private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
        private val turns = Mutex()
        private val mutable = MutableStateFlow<OnSpeaker?>(null)
        private val leaving = MutableSharedFlow<Left>(extraBufferCapacity = 1)
        private var cast: Cast? = null
        private var book: Listening? = null
        private var job: Job? = null
        private var volumeJob: Job? = null

        /** The volume last asked for and not yet sent: a run of presses sends only where it ended up. */
        private val wantedVolume = MutableStateFlow<Int?>(null)
        private var volumeMoves = 0
        private var volumeSentAt = 0L

        /** Null while the phone plays. */
        val state: StateFlow<OnSpeaker?> = mutable.asStateFlow()

        /** Each book handed back to the phone, for the phone's player to go on from where the speaker was. */
        val left: SharedFlow<Left> = leaving.asSharedFlow()

        /** Plays [listening] on [speaker] from [from], at [speed]; whatever it was playing for us stops. */
        fun start(
            speaker: Speaker,
            listening: Listening,
            from: Double,
            speed: Float,
        ) {
            job?.cancel()
            book = listening
            // A new speed or a new book on the same speaker is no reason for
            // its volume to vanish meanwhile.
            val volume = mutable.value?.takeIf { it.speaker.id == speaker.id }?.volume
            mutable.value = OnSpeaker(speaker, speed = speed, seconds = from, volume = volume)
            awake.hold()
            watchVolume(speaker)
            job =
                scope.launch {
                    try {
                        turns.withLock { cast = handOver(speaker, listening, from, speed) }
                        follow(listening)
                    } catch (failure: ApiFailure) {
                        failed(failure.message)
                    } catch (failure: IOException) {
                        failed(speakerProblem(speaker, failure))
                    }
                }
        }

        fun toggle() = press { if (mutable.value?.playing == true) it.pause() else it.play() }

        fun resume() = press { it.play() }

        fun pause() = press { it.pause() }

        fun seekTo(seconds: Double) {
            mutable.update { it?.copy(seconds = seconds) }
            press { it.seekTo(seconds) }
        }

        /** The speaker to [volume], shown at once and sent as soon as the last one is done. */
        fun setVolume(volume: Int) {
            if (mutable.value?.volume == null) return
            val to = volume.coerceIn(0, MAX_VOLUME)
            volumeMoves += 1
            mutable.update { it?.copy(volume = to) }
            wantedVolume.value = to
        }

        /** Whether a volume key means the speaker: the phone's own volume is not what is playing the book. */
        val hasVolume: Boolean get() = mutable.value?.volume != null

        fun louder() {
            mutable.value?.volume?.let { setVolume(it + VOLUME_STEP) }
        }

        fun quieter() {
            mutable.value?.volume?.let { setVolume(it - VOLUME_STEP) }
        }

        /**
         * The phone takes the book back: the speaker stops, and is told
         * nothing more. Answers where the book had got to; unless the book
         * is being put away altogether ([handBack] false), [left] says so too.
         */
        suspend fun leave(
            why: String? = null,
            handBack: Boolean = true,
        ): Double? {
            job?.cancel()
            volumeJob?.cancel()
            val seconds = mutable.value?.seconds
            val listening = book
            turns.withLock {
                try {
                    cast?.stop()
                } catch (_: IOException) {
                    // A speaker gone from the network is as stopped as it needs to be.
                }
                cast = null
            }
            if (listening != null && seconds != null) {
                saver.save(listening.editionId, seconds, listening.timeline, stopped = true)
            }
            mutable.value = null
            book = null
            awake.release()
            if (handBack && listening != null && seconds != null) {
                leaving.tryEmit(Left(listening.editionId, seconds, why))
            }
            return seconds
        }

        /**
         * The book onto [speaker]: taken up as it is where the speaker is
         * already playing this book at this speed, so nothing stops; loaded
         * from [from] where it is not.
         */
        private suspend fun handOver(
            speaker: Speaker,
            listening: Listening,
            from: Double,
            speed: Float,
        ): Cast {
            cast?.takeIf { it.speaker.id != speaker.id }?.stop()
            val request = CastLinksRequest(listening.editionId, from, speed, accepts(speaker))
            val plan = Plan.of(apiCall { api.castLinks(request) })
            val next = Cast(speaker, plan, AvTransport(soap, speaker.avTransport)) { item(listening, plan, it) }
            if (!next.adopt()) next.load(from)
            return next
        }

        /**
         * The speaker's volume for as long as it has the book: changes sent
         * one at a time, and asked after every few seconds, since its own
         * buttons and the Sonos app move it too. None of this takes a turn
         * with the transport, so a press never waits on a slow poll.
         */
        private fun watchVolume(speaker: Speaker) {
            volumeJob?.cancel()
            wantedVolume.value = null
            val control = speaker.volumeControl(soap) ?: return
            volumeJob =
                scope.launch {
                    launch { wantedVolume.filterNotNull().collect { sendVolume(speaker, control, it) } }
                    while (isActive) {
                        askVolume(control)
                        delay(VOLUME_POLL_MS)
                    }
                }
        }

        private suspend fun sendVolume(
            speaker: Speaker,
            control: VolumeControl,
            to: Int,
        ) {
            try {
                val now = SystemClock.elapsedRealtime()
                if (now - volumeSentAt > VOLUME_RUN_MS) control.beforeMoving()
                volumeSentAt = now
                control.setVolume(to)
            } catch (failure: IOException) {
                // The next asking puts the slider back where the speaker really is.
                mutable.update { it?.copy(problem = speakerProblem(speaker, failure)) }
            }
            wantedVolume.compareAndSet(to, null)
        }

        /** What the speaker says, unless the reader has moved it since asking: their move is the newer. */
        private suspend fun askVolume(control: VolumeControl) {
            val moves = volumeMoves
            val heard =
                try {
                    control.volume()
                } catch (_: IOException) {
                    // The transport's asking decides whether a speaker has
                    // gone; this keeps what it last heard.
                    null
                }
            if (heard != null && moves == volumeMoves && wantedVolume.value == null) {
                mutable.update { it?.copy(volume = heard) }
            }
        }

        /**
         * Each second: where the speaker is, saved every ten while it plays
         * and once when it stops. Thirty asks without an answer, while the
         * phone is on the network to hear one, and the book comes back to
         * the phone; so does five minutes paused.
         */
        private suspend fun follow(listening: Listening) {
            var misses = 0
            var wasPlaying = true
            val pace = Pace(SystemClock.elapsedRealtime())
            while (scope.isActive) {
                delay(POLL_MS)
                val seen = ask()
                if (seen == null) {
                    if (awake.onLan()) misses += 1
                    if (misses >= LOST_AFTER) return lost()
                    continue
                }
                misses = 0
                val now = SystemClock.elapsedRealtime()
                if (pace.idle(now, seen.playing)) return idled()
                awake.hold()
                if (seen.playing) sleepIfDue(listening, seen.seconds)
                show(seen)
                val stopping = wasPlaying && !seen.playing
                if (pace.save(now, seen.playing, stopping)) {
                    saver.save(listening.editionId, seen.seconds, listening.timeline, stopped = stopping)
                }
                wasPlaying = seen.playing
            }
        }

        /** The speaker's answer, or null when it gave none. */
        private suspend fun ask(): Seen? =
            try {
                turns.withLock { cast?.poll() }
            } catch (_: IOException) {
                null
            }

        private fun show(seen: Seen) {
            mutable.update {
                val problem =
                    when {
                        seen.stalled -> "${it?.speaker?.name} stopped playing and would not start again."
                        seen.playing -> null
                        else -> it?.problem
                    }
                it?.copy(playing = seen.playing, loading = seen.loading, seconds = seen.seconds, problem = problem)
            }
        }

        private fun lost() {
            val name = mutable.value?.speaker?.name ?: "the speaker"
            scope.launch { leave("Lost touch with $name. The book is back on this phone.") }
        }

        private fun idled() {
            scope.launch { leave() }
        }

        /** The sleep timer, which the phone's player would have kept, kept here. */
        private suspend fun sleepIfDue(
            listening: Listening,
            seconds: Double,
        ) {
            val chapter = listening.timeline.chapterAt(seconds)?.startSeconds
            if (sleepDue(sleepTimer.sleep.value, SystemClock.elapsedRealtime(), chapter)) {
                sleepTimer.set(Sleep.Off)
                turns.withLock { cast?.pause() }
            }
        }

        private fun press(action: suspend (Cast) -> Unit) {
            scope.launch {
                try {
                    turns.withLock { cast?.let { action(it) } }
                } catch (failure: IOException) {
                    mutable.update { it?.copy(problem = speakerProblem(it.speaker, failure)) }
                }
            }
        }

        private fun failed(message: String?) {
            val said = message ?: "The speaker could not play this book."
            volumeJob?.cancel()
            mutable.update { it?.copy(playing = false, loading = false, problem = said, volume = null) }
            awake.release()
        }

        private suspend fun accepts(speaker: Speaker): List<String> {
            val control = speaker.connectionManager ?: return emptyList()
            return try {
                ConnectionManager(soap, control).accepts()
            } catch (_: IOException) {
                // Nothing said is nothing trusted: every file is rendered.
                emptyList()
            }
        }

        private companion object {
            const val POLL_MS = 1_000L

            /** Thirty asks with no answer, half a minute at the least: the speaker has left the network. */
            const val LOST_AFTER = 30

            /** One press of a volume key. */
            const val VOLUME_STEP = 5

            const val VOLUME_POLL_MS = 5_000L

            /** Changes closer together than this are one run of them: one drag, or a key held down. */
            const val VOLUME_RUN_MS = 3_000L
        }
    }

/**
 * When a book on a speaker is saved and when it has sat idle, kept by the
 * phone's elapsed clock rather than by counting asks. An ask is a second's
 * wait and then however long the speaker takes to answer, a second and a half
 * more from a Sonos, so ten asks are not ten seconds.
 */
internal class Pace(
    start: Long,
) {
    private var savedAt = start
    private var playingAt = start

    /** Whether to save at [now]: once on stopping, and every ten seconds while it plays. */
    fun save(
        now: Long,
        playing: Boolean,
        stopping: Boolean,
    ): Boolean {
        val due = stopping || (playing && now - savedAt >= SAVE_MS)
        if (due) savedAt = now
        return due
    }

    /** Whether the speaker has gone five minutes without playing. */
    fun idle(
        now: Long,
        playing: Boolean,
    ): Boolean {
        if (playing) playingAt = now
        return now - playingAt >= IDLE_MS
    }

    private companion object {
        /** The phone's ten seconds. */
        const val SAVE_MS = 10_000L

        /** Five minutes paused or stopped on the speaker. */
        const val IDLE_MS = 300_000L
    }
}

/** What a speaker shows for stretch [index]: the chapter it starts in, the book, its authors. */
internal fun item(
    listening: Listening,
    plan: Plan,
    index: Int,
): SpeakerItem {
    val start = plan.stretches.getOrNull(index)?.bookStart ?: 0.0
    val chapter =
        listening
            .timeline
            .chapterAt(start)
            ?.title
            ?.takeIf { it.isNotBlank() }
    return SpeakerItem(
        title = chapter ?: listening.title,
        book = listening.title,
        author = listening.authors.joinToString(", "),
    )
}

/** A refusal in words: what the speaker would not do, said as the reader would want it. */
internal fun speakerProblem(
    speaker: Speaker,
    failure: IOException,
): String =
    when (val code = (failure as? SoapFault)?.code) {
        "714", "715", "716" -> "${speaker.name} would not play this book's audio."
        "1023" -> "${speaker.name} refused the book's details."
        null -> "${speaker.name} did not answer."
        else -> "${speaker.name} refused (error $code)."
    }

package com.fabledsword.librarian.player

import android.content.ComponentName
import android.content.Context
import android.net.Uri
import android.os.SystemClock
import androidx.core.content.ContextCompat
import androidx.media3.common.MediaItem
import androidx.media3.common.MediaMetadata
import androidx.media3.common.Player
import androidx.media3.session.MediaController
import androidx.media3.session.SessionToken
import com.fabledsword.librarian.api.ApiFailure
import com.fabledsword.librarian.api.BookDetail
import com.fabledsword.librarian.api.Tracks
import com.fabledsword.librarian.offline.streamAddress
import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionState
import com.fabledsword.librarian.speaker.Left
import com.fabledsword.librarian.speaker.Speaker
import com.fabledsword.librarian.speaker.SpeakerPlayback
import com.fabledsword.librarian.ui.joinNames
import dagger.hilt.android.qualifiers.ApplicationContext
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.flow.flowOn
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import java.util.concurrent.ExecutionException
import javax.inject.Inject
import javax.inject.Singleton
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

data class PlayerUiState(
    val book: Listening? = null,
    val playing: Boolean = false,
    /** Opening a book, or waiting on the stream. */
    val loading: Boolean = false,
    val seconds: Double = 0.0,
    val speed: Float = 1f,
    val sleep: Sleep = Sleep.Off,
    val sleepMinutes: Int? = null,
    val skipSilence: Boolean = false,
    /** How far back and on the skip buttons go. */
    val skips: Skips = Skips(),
    val problem: String? = null,
    /** The speaker the book is playing on, by name; null while the phone plays it. */
    val speaker: String? = null,
)

/**
 * The screens' side of the player: opens a book in the service and sends it
 * the reader's presses, through a MediaController as every Media3 app does.
 * While the book is on a speaker the presses go there instead, and the
 * phone plays nothing. A function for each press.
 */
@Suppress("TooManyFunctions")
@Singleton
class PlayerController
    @Inject
    constructor(
        @ApplicationContext private val context: Context,
        private val opener: BookOpener,
        private val saver: PositionSaver,
        private val nowPlaying: NowPlaying,
        private val sleepTimer: SleepTimer,
        private val prefs: ListeningPrefs,
        private val speakers: SpeakerPlayback,
        session: Session,
    ) {
        private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
        private var controller: MediaController? = null
        private val opening = MutableStateFlow(false)
        private val problem = MutableStateFlow<String?>(null)

        init {
            // Signed out, perhaps by the server: nobody's book goes on playing.
            scope.launch { session.state.collect { if (it is SessionState.SignedOut) stop() } }
            scope.launch { speakers.left.collect { back(it) } }
        }

        /** Read twice a second while a screen shows it, and not at all otherwise. */
        val state: Flow<PlayerUiState> =
            flow {
                while (true) {
                    emit(snapshot())
                    delay(TICK_MS)
                }
            }.distinctUntilChanged().flowOn(Dispatchers.Main)

        /**
         * How loud the speaker playing the book plays, 0 to 100; null when
         * it cannot be changed from here. Not part of [state], whose half
         * second a slider being moved would show as a jump back.
         */
        val speakerVolume: Flow<Int?> = speakers.state.map { it?.volume }.distinctUntilChanged()

        /** The book and where in it, while one is open. */
        fun here(): Pair<Listening, Double>? {
            val player = controller
            val book = nowPlaying.book.value ?: return null
            val onSpeaker = speakers.state.value
            return when {
                onSpeaker != null -> book to onSpeaker.seconds
                // While a book opens, the phone's player still holds the last one.
                player != null && loaded(player, book.editionId) -> book to bookSeconds(player, book)
                else -> null
            }
        }

        /** Plays [book] from where the reader left it; the same book again only carries on. */
        fun play(book: BookDetail) = start(book.id) { opener.open(book) }

        /** Plays a book known only by its edition: a kept one, perhaps with no server to ask. */
        fun play(editionId: String) = start(editionId) { opener.open(editionId) }

        private fun start(
            editionId: String,
            book: suspend () -> Opened?,
        ) {
            scope.launch {
                val player = connected()
                val onSpeaker = speakers.state.value
                if (nowPlaying.book.value?.editionId == editionId && (onSpeaker != null || loaded(player, editionId))) {
                    when {
                        onSpeaker == null -> player.play()
                        !onSpeaker.playing -> speakers.toggle()
                    }
                    return@launch
                }
                opening.value = true
                problem.value = null
                try {
                    open(player, book())
                } catch (failure: ApiFailure) {
                    problem.value = failure.message
                } finally {
                    opening.value = false
                }
            }
        }

        private suspend fun open(
            player: MediaController,
            opened: Opened?,
        ) {
            if (opened == null) {
                problem.value = "This book has nothing to play."
                return
            }
            // The book being left is told where it was left, before it loses the player.
            here()?.let { (left, seconds) -> saver.save(left.editionId, seconds, left.timeline, stopped = true) }
            nowPlaying.start(opened.listening)
            // The phone holds the book either way, so the notification and the lock screen show it.
            player.setMediaItems(opened.items, opened.startIndex, opened.startMs)
            player.setPlaybackSpeed(prefs.speed())
            val onSpeaker = speakers.state.value
            if (onSpeaker != null) {
                // On a speaker, a new book goes to the speaker, and the phone's player is not readied.
                val from = opened.listening.timeline.secondsOf(opened.startIndex, opened.startMs / MS_PER_SECOND)
                speakers.start(onSpeaker.speaker, opened.listening, from, prefs.speed())
                return
            }
            player.prepare()
            player.play()
        }

        fun toggle() {
            if (speakers.state.value != null) return speakers.toggle()
            val player = controller ?: return
            if (player.isPlaying) player.pause() else player.play()
        }

        /** To a point in the book, whichever track it falls in. */
        fun seekTo(seconds: Double) {
            val player = controller
            val book = nowPlaying.book.value
            when {
                speakers.state.value != null -> speakers.seekTo(seconds)
                player != null && book != null -> {
                    val place = book.timeline.placeOf(seconds)
                    player.seekTo(place.track, (place.offsetSeconds * MS_PER_SECOND).toLong())
                }
            }
        }

        /** On a speaker, a new speed is a new set of links, from where the book has got to. */
        fun setSpeed(speed: Float) {
            prefs.rememberSpeed(speed)
            val onSpeaker = speakers.state.value
            val (book, seconds) = here() ?: (null to 0.0)
            if (onSpeaker != null && book != null) {
                speakers.start(onSpeaker.speaker, book, seconds, speed)
            } else {
                controller?.setPlaybackSpeed(speed)
            }
        }

        /** The book goes to [speaker] from where it is; the service quiets the phone's player as it does. */
        fun castTo(speaker: Speaker) {
            val (book, seconds) = here() ?: return
            speakers.start(speaker, book, seconds, prefs.speed())
        }

        fun setSpeakerVolume(volume: Int) = speakers.setVolume(volume)

        /** The phone takes the book back from the speaker; [back] puts it where the speaker had got to. */
        fun castToPhone() {
            scope.launch { speakers.leave() }
        }

        /**
         * A book back from a speaker, whether the reader asked or the speaker
         * stopped answering or sat paused: the phone holds it, paused, where
         * the speaker had got to, and says why when the reader did not ask.
         * One the phone does not hold is opened, from the place just saved.
         */
        private suspend fun back(left: Left) {
            if (nowPlaying.book.value?.editionId != left.editionId) return
            left.why?.let { problem.value = it }
            val player = connected()
            if (loaded(player, left.editionId)) {
                // A book opened while on the speaker was given to the phone's player but never readied.
                if (player.playbackState == Player.STATE_IDLE) player.prepare()
                seekTo(left.seconds)
            } else {
                play(left.editionId)
            }
        }

        /** Whether the phone's player holds [editionId], not merely some book. */
        private fun loaded(
            player: MediaController,
            editionId: String,
        ): Boolean = player.currentMediaItem?.mediaId?.substringBefore(ID_SEPARATOR) == editionId

        fun stop() {
            if (speakers.state.value != null) scope.launch { speakers.leave(handBack = false) }
            controller?.run {
                stop()
                clearMediaItems()
            }
            nowPlaying.clear()
            sleepTimer.set(Sleep.Off)
        }

        private fun snapshot(): PlayerUiState {
            val book = nowPlaying.book.value
            val player = controller
            val sleep = sleepTimer.sleep.value
            val onSpeaker = speakers.state.value
            if (onSpeaker != null) {
                return PlayerUiState(
                    book = book,
                    playing = onSpeaker.playing,
                    loading = opening.value || onSpeaker.loading,
                    seconds = onSpeaker.seconds,
                    speed = prefs.speed(),
                    sleep = sleep,
                    sleepMinutes = minutesLeft(sleep, SystemClock.elapsedRealtime()),
                    problem = onSpeaker.problem ?: problem.value,
                    speaker = onSpeaker.speaker.name,
                )
            }
            return PlayerUiState(
                book = book,
                playing = player?.isPlaying == true,
                loading = opening.value || player?.playbackState == Player.STATE_BUFFERING,
                seconds = if (player != null && book != null) bookSeconds(player, book) else 0.0,
                speed = player?.playbackParameters?.speed ?: prefs.speed(),
                sleep = sleep,
                sleepMinutes = minutesLeft(sleep, SystemClock.elapsedRealtime()),
                problem = problem.value,
            )
        }

        private suspend fun connected(): MediaController {
            controller?.let { return it }
            val token = SessionToken(context, ComponentName(context, PlaybackService::class.java))
            val future = MediaController.Builder(context, token).buildAsync()
            val built =
                suspendCancellableCoroutine { waiting ->
                    future.addListener(
                        {
                            try {
                                waiting.resume(future.get())
                            } catch (failed: ExecutionException) {
                                waiting.resumeWithException(failed.cause ?: failed)
                            }
                        },
                        ContextCompat.getMainExecutor(context),
                    )
                    waiting.invokeOnCancellation { future.cancel(true) }
                }
            controller = built
            return built
        }

        private companion object {
            const val TICK_MS = 500L
            const val MS_PER_SECOND = 1000.0
        }
    }

/**
 * One item per track, each carrying the book's title and cover. The address
 * goes as the request's URI too, which is what reaches the session.
 */
fun items(
    book: BookDetail,
    tracks: Tracks,
): List<MediaItem> {
    val metadata =
        MediaMetadata
            .Builder()
            .setTitle(book.title)
            .setArtist(joinNames(book.authors))
            .setAlbumTitle(book.title)
            .setArtworkUri(book.coverUrl?.let(Uri::parse))
            .build()
    return tracks.tracks.map { track ->
        val uri = Uri.parse(streamAddress(track.streamUrl))
        MediaItem
            .Builder()
            .setMediaId("${book.id}$ID_SEPARATOR${track.id}")
            .setUri(uri)
            .setRequestMetadata(
                MediaItem.RequestMetadata
                    .Builder()
                    .setMediaUri(uri)
                    .build(),
            ).setMediaMetadata(metadata)
            .build()
    }
}

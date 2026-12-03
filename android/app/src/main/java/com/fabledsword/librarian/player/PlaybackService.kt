package com.fabledsword.librarian.player

import android.app.PendingIntent
import android.content.Intent
import android.os.SystemClock
import androidx.annotation.OptIn
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.cache.Cache
import androidx.media3.datasource.cache.CacheDataSource
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.DefaultLoadControl
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.session.MediaLibraryService
import androidx.media3.session.MediaSession
import com.fabledsword.librarian.MainActivity
import com.fabledsword.librarian.api.LibraryApi
import com.fabledsword.librarian.offline.AutoKeep
import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.speaker.SpeakerPlayback
import com.fabledsword.librarian.ui.Covers
import dagger.hilt.android.AndroidEntryPoint
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import okhttp3.OkHttpClient
import javax.inject.Inject

/**
 * The player, kept by a foreground service so it plays on with the screen
 * off and the app away. Media3 owns the notification, the lock screen and
 * the Bluetooth and headset buttons through the session, whose next and
 * previous skip as a book's do ([SkippingPlayer]); this owns saving
 * the position and the sleep timer, because both must go on without a screen.
 * A library session, so Android Auto can browse it ([LibraryTree]).
 */
@AndroidEntryPoint
class PlaybackService : MediaLibraryService() {
    @Inject
    lateinit var client: OkHttpClient

    @Inject
    lateinit var nowPlaying: NowPlaying

    @Inject
    lateinit var sleepTimer: SleepTimer

    @Inject
    lateinit var silence: SilenceSkipping

    @Inject
    lateinit var skipLengths: SkipLengths

    @Inject
    lateinit var saver: PositionSaver

    @Inject
    lateinit var covers: Covers

    @Inject
    lateinit var library: LibraryApi

    @Inject
    lateinit var opener: BookOpener

    @Inject
    lateinit var signedIn: Session

    @Inject
    lateinit var prefs: ListeningPrefs

    @Inject
    lateinit var cache: Cache

    @Inject
    lateinit var autoKeep: AutoKeep

    @Inject
    lateinit var speakers: SpeakerPlayback

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private var session: MediaLibrarySession? = null
    private var ticking: Job? = null
    private var shakes: ShakeWatch? = null

    // Silence skipping is ExoPlayer's, which Media3 marks unstable.
    @OptIn(UnstableApi::class)
    override fun onCreate() {
        super.onCreate()
        val player = buildPlayer()
        // A shake, while a timer runs: as long again from now, at full volume.
        val watch =
            ShakeWatch(this) {
                sleepTimer.set(extended(sleepTimer.sleep.value, SystemClock.elapsedRealtime()))
                player.volume = 1f
            }
        shakes = watch
        // Media3's own: the quiet is passed over in the decoded audio, as the player screen asks.
        scope.launch { silence.on.collect { player.skipSilenceEnabled = it } }
        // A timer running is listened for shakes; none, and the book is at its own volume.
        scope.launch {
            sleepTimer.sleep.collect {
                watch.watch(it is Sleep.At)
                if (it == Sleep.Off) player.volume = 1f
            }
        }
        player.addListener(
            object : Player.Listener {
                override fun onIsPlayingChanged(isPlaying: Boolean) {
                    if (isPlaying) tick(player)
                }

                // Paused or finished, not merely buffering: only these end a stretch of listening.
                override fun onPlayWhenReadyChanged(
                    playWhenReady: Boolean,
                    reason: Int,
                ) {
                    if (speakers.state.value != null) {
                        // On a speaker the phone plays nothing, and saves nothing: presses from outside
                        // the app go to the speaker through the session, and whatever else wakes the
                        // phone's player is put back to sleep.
                        ticking?.cancel()
                        if (playWhenReady) player.pause()
                        return
                    }
                    if (!playWhenReady && stepsBackOnPause(reason)) stepBack(player)
                    if (!playWhenReady) stopped(player)
                }

                // A call or a navigation prompt holds the book without pausing it: the same step back.
                override fun onPlaybackSuppressionReasonChanged(reason: Int) {
                    val held = reason == Player.PLAYBACK_SUPPRESSION_REASON_TRANSIENT_AUDIO_FOCUS_LOSS
                    if (held && player.playWhenReady) stepBack(player)
                }

                override fun onPlaybackStateChanged(playbackState: Int) {
                    if (playbackState == Player.STATE_ENDED) stopped(player)
                }
            },
        )
        val tree = LibraryTree(library, opener, signedIn, scope) { opened -> started(player, opened) }
        // Next and previous, from the headset, the car or the notification, skip rather than change track.
        val skipping = SkippingPlayer(player, { skipLengths.skips.value }) { playing(player) }
        // On a speaker, the session shows and steers the speaker.
        val shown = OnSpeakerPlayer(skipping, speakers, { skipLengths.skips.value }) { playing(player) }
        scope.launch {
            speakers.state.collect {
                // The phone's player falls quiet the moment the book goes to a speaker.
                if (it != null && player.playWhenReady) player.pause()
                shown.speakerChanged()
            }
        }
        val built =
            MediaLibrarySession
                .Builder(this, shown, tree)
                .setMediaButtonPreferences(skipButtons(skipLengths.skips.value))
                .setSessionActivity(openApp())
                .setBitmapLoader(CoverBitmaps(covers, scope))
                .build()
        session = built
        // New lengths reach the buttons drawn outside the app and what controllers are told.
        scope.launch {
            skipLengths.skips.collect {
                built.setMediaButtonPreferences(skipButtons(it))
                skipping.skipsChanged()
            }
        }
    }

    @OptIn(UnstableApi::class)
    private fun buildPlayer(): ExoPlayer {
        // A kept book plays from the phone; anything else streams, and is not
        // written to the cache, which holds only what was kept whole.
        val streams =
            CacheDataSource
                .Factory()
                .setCache(cache)
                .setUpstreamDataSourceFactory(OkHttpDataSource.Factory(client))
                .setCacheWriteDataSinkFactory(null)
        val speech =
            AudioAttributes
                .Builder()
                .setUsage(C.USAGE_MEDIA)
                .setContentType(C.AUDIO_CONTENT_TYPE_SPEECH)
                .build()
        return ExoPlayer
            .Builder(this)
            .setMediaSourceFactory(DefaultMediaSourceFactory(this).setDataSourceFactory(streams))
            // Handles audio focus: a call or a navigation prompt pauses or ducks the book.
            .setAudioAttributes(speech, true)
            // Headphones pulled out pause rather than play aloud.
            .setHandleAudioBecomingNoisy(true)
            .setWakeMode(C.WAKE_MODE_NETWORK)
            // What was just heard stays buffered, so the step back on a pause and a short skip back
            // replay it rather than fetch it again.
            .setLoadControl(DefaultLoadControl.Builder().setBackBuffer(BACK_BUFFER_MS, true).build())
            .build()
    }

    /**
     * A second back on a pause, so playing again overlaps the moment it
     * stopped: an output waking up, Bluetooth above all, swallows the first of
     * what it is sent, and a word heard twice is better than one lost.
     * Done at the pause rather than the play, so it is buffered by the time
     * play is pressed, and a seek made while paused simply goes where it was sent.
     */
    private fun stepBack(player: Player) {
        if (player.playbackState == Player.STATE_IDLE || player.playbackState == Player.STATE_ENDED) return
        skipBy(player, playing(player), -PAUSE_STEP_BACK_SECONDS)
    }

    private fun openApp(): PendingIntent {
        val intent = Intent(this, MainActivity::class.java).setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP)
        return PendingIntent.getActivity(
            this,
            0,
            intent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
    }

    /** While playing: the sleep timer each second, the position every ten. */
    private fun tick(player: Player) {
        if (ticking?.isActive == true) return
        ticking =
            scope.launch {
                var beats = 0
                while (isActive) {
                    delay(TICK_MS)
                    val book = playing(player) ?: continue
                    val seconds = bookSeconds(player, book)
                    val chapter = book.timeline.chapterAt(seconds)?.startSeconds
                    val sleep = sleepTimer.sleep.value
                    val now = SystemClock.elapsedRealtime()
                    if (sleepDue(sleep, now, chapter)) {
                        sleepTimer.set(Sleep.Off)
                        player.pause()
                        player.volume = 1f
                    } else {
                        // The last half minute fades, so the book is not cut off mid-word.
                        player.volume = sleepVolume(sleep, now, toChapterEnd(sleep, book, seconds, player))
                    }
                    beats += 1
                    if (beats % SAVE_EVERY_TICKS == 0) {
                        saver.save(book.editionId, seconds, book.timeline)
                        // Playing, on any network, is the say-so to keep it whole; near the end, the next one.
                        autoKeep.opened(book.editionId)
                        autoKeep.listened(book.editionId, book.timeline.percentAt(seconds) / PERCENT)
                    }
                }
            }
    }

    /** A pause, the end, a lost connection: a stretch of listening is over, which the server is told once. */
    private fun stopped(player: Player) {
        ticking?.cancel()
        val book = playing(player) ?: return
        val seconds = bookSeconds(player, book)
        scope.launch { saver.save(book.editionId, seconds, book.timeline, stopped = true) }
    }

    /**
     * The book the player is actually on. Each item's id begins with its
     * edition's, so a moment where the app has moved to the next book and the
     * player has not yet cannot save one book's place against the other.
     */
    private fun playing(player: Player): Listening? {
        val book = nowPlaying.book.value ?: return null
        val edition = player.currentMediaItem?.mediaId?.substringBefore(ID_SEPARATOR)
        return book.takeIf { it.editionId == edition }
    }

    /** A book a browser chose: the one being left is told where it was left, and the new one takes over. */
    private fun started(
        player: Player,
        opened: Opened,
    ) {
        playing(player)?.let { left ->
            val seconds = bookSeconds(player, left)
            scope.launch { saver.save(left.editionId, seconds, left.timeline, stopped = true) }
        }
        nowPlaying.start(opened.listening)
        player.setPlaybackSpeed(prefs.speed())
    }

    override fun onGetSession(controllerInfo: MediaSession.ControllerInfo): MediaLibrarySession? = session

    override fun onTaskRemoved(rootIntent: Intent?) {
        // Swiping the app away keeps a playing book playing, as every audio app
        // does; a paused one goes, and its notification with it.
        val player = session?.player
        if (player == null || !player.playWhenReady || player.playbackState == Player.STATE_ENDED) stopSelf()
        super.onTaskRemoved(rootIntent)
    }

    override fun onDestroy() {
        shakes?.watch(false)
        scope.cancel()
        session?.run {
            player.release()
            release()
        }
        session = null
        super.onDestroy()
    }

    private companion object {
        const val TICK_MS = 1_000L

        // The web player's ten seconds.
        const val SAVE_EVERY_TICKS = 10
        const val PERCENT = 100.0
        const val PAUSE_STEP_BACK_SECONDS = 1.0

        // The longest skip back offered (SKIP_CHOICES).
        const val BACK_BUFFER_MS = 60_000
    }
}

/**
 * Whether a pause for this reason steps back: one asked for by a person —
 * through the app, the notification, a headset, the car or the sleep timer —
 * or forced by another app's sound or by headphones coming out. Not the book
 * coming to its end, which has nothing more to play.
 */
fun stepsBackOnPause(reason: Int): Boolean = reason in STEP_BACK_REASONS

private val STEP_BACK_REASONS =
    setOf(
        Player.PLAY_WHEN_READY_CHANGE_REASON_USER_REQUEST,
        Player.PLAY_WHEN_READY_CHANGE_REASON_AUDIO_FOCUS_LOSS,
        Player.PLAY_WHEN_READY_CHANGE_REASON_AUDIO_BECOMING_NOISY,
    )

/** Where the player is, in book seconds. */
fun bookSeconds(
    player: Player,
    book: Listening,
): Double = book.timeline.secondsOf(player.currentMediaItemIndex, player.currentPosition / MS_PER_SECOND)

private const val MS_PER_SECOND = 1000.0

/** For a timer set to the chapter's end: how long is left of it at the speed playing, else null. */
private fun toChapterEnd(
    sleep: Sleep,
    book: Listening,
    seconds: Double,
    player: Player,
): Long? {
    if (sleep !is Sleep.EndOfChapter) return null
    val left = book.timeline.nextChapter(seconds) - seconds
    return (left / player.playbackParameters.speed * MS_PER_SECOND).toLong()
}

/** Between the edition and the track in an item's id. */
const val ID_SEPARATOR = ':'

package com.fabledsword.librarian.player

import androidx.annotation.OptIn
import androidx.media3.common.DeviceInfo
import androidx.media3.common.ForwardingSimpleBasePlayer
import androidx.media3.common.PlaybackParameters
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import com.fabledsword.librarian.speaker.MAX_VOLUME
import com.fabledsword.librarian.speaker.SpeakerPlayback
import com.google.common.util.concurrent.Futures
import com.google.common.util.concurrent.ListenableFuture

/**
 * The player as the session shows it while the book is on a speaker: the
 * notification, the lock screen, a headset and the car see the speaker's
 * place and whether it plays, and their presses go to the speaker. Playing
 * there keeps the app in the foreground as playing here does, so a phone
 * with its screen off goes on asking the speaker where it is. The phone's
 * own player holds the book, paused, meanwhile; with no speaker, every call
 * passes through.
 */
@OptIn(UnstableApi::class)
class OnSpeakerPlayer(
    player: Player,
    private val speakers: SpeakerPlayback,
    private val skips: () -> Skips,
    private val book: () -> Listening?,
) : ForwardingSimpleBasePlayer(player) {
    /** The speaker's state changed: controllers are told. */
    fun speakerChanged() = invalidateState()

    override fun getState(): State {
        val state = super.getState()
        val on = speakers.state.value
        val listening = book()
        // A session with nothing in its playlist can only be idle, so a book is shown only once the phone holds it.
        if (on == null || listening == null || state.playlist.isEmpty()) return state
        val place = listening.timeline.placeOf(on.seconds)
        val ms = (place.offsetSeconds * MS_PER_SECOND).toLong()
        val position =
            if (on.playing) PositionSupplier.getExtrapolating(ms, on.speed) else PositionSupplier.getConstant(ms)
        val shown = state.buildUpon()
        on.volume?.let { volume ->
            // The session plays remotely at the speaker's volume, so Android sends it the volume keys
            // while the book plays, from anywhere: the lock screen, another app.
            shown
                .setDeviceInfo(SPEAKER_DEVICE)
                .setDeviceVolume(volume)
                .setIsDeviceMuted(false)
                .setAvailableCommands(
                    state.availableCommands
                        .buildUpon()
                        .addAll(
                            Player.COMMAND_GET_DEVICE_VOLUME,
                            Player.COMMAND_SET_DEVICE_VOLUME_WITH_FLAGS,
                            Player.COMMAND_ADJUST_DEVICE_VOLUME_WITH_FLAGS,
                        ).build(),
                )
        }
        return shown
            .setPlayWhenReady(on.playing, Player.PLAY_WHEN_READY_CHANGE_REASON_REMOTE)
            .setPlaybackState(if (on.playing && on.loading) Player.STATE_BUFFERING else Player.STATE_READY)
            .setPlaybackSuppressionReason(Player.PLAYBACK_SUPPRESSION_REASON_NONE)
            .setIsLoading(false)
            .setCurrentMediaItemIndex(place.track.coerceIn(0, state.playlist.lastIndex))
            .setContentPositionMs(position)
            .setPlaybackParameters(PlaybackParameters(on.speed))
            .build()
    }

    override fun handleSetPlayWhenReady(playWhenReady: Boolean): ListenableFuture<*> {
        if (speakers.state.value == null) return super.handleSetPlayWhenReady(playWhenReady)
        if (playWhenReady) speakers.resume() else speakers.pause()
        return Futures.immediateVoidFuture()
    }

    // A skip is by the reader's lengths, as on the phone; a place on the scrubber is a place in the book.
    override fun handleSeek(
        mediaItemIndex: Int,
        positionMs: Long,
        seekCommand: Int,
    ): ListenableFuture<*> {
        val on = speakers.state.value
        val listening = book()
        if (on == null || listening == null) return super.handleSeek(mediaItemIndex, positionMs, seekCommand)
        val to =
            skipFor(seekCommand, skips())?.let { on.seconds + it }
                ?: listening.timeline.secondsOf(mediaItemIndex, positionMs.coerceAtLeast(0) / MS_PER_SECOND)
        speakers.seekTo(to.coerceAtLeast(0.0))
        return Futures.immediateVoidFuture()
    }

    override fun handleSetDeviceVolume(
        deviceVolume: Int,
        flags: Int,
    ): ListenableFuture<*> {
        if (speakers.state.value == null) return super.handleSetDeviceVolume(deviceVolume, flags)
        speakers.setVolume(deviceVolume)
        return Futures.immediateVoidFuture()
    }

    override fun handleIncreaseDeviceVolume(flags: Int): ListenableFuture<*> {
        if (speakers.state.value == null) return super.handleIncreaseDeviceVolume(flags)
        speakers.louder()
        return Futures.immediateVoidFuture()
    }

    override fun handleDecreaseDeviceVolume(flags: Int): ListenableFuture<*> {
        if (speakers.state.value == null) return super.handleDecreaseDeviceVolume(flags)
        speakers.quieter()
        return Futures.immediateVoidFuture()
    }
}

private const val MS_PER_SECOND = 1000.0

@OptIn(UnstableApi::class)
private val SPEAKER_DEVICE =
    DeviceInfo
        .Builder(DeviceInfo.PLAYBACK_TYPE_REMOTE)
        .setMinVolume(0)
        .setMaxVolume(MAX_VOLUME)
        .build()

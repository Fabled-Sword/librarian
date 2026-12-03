package com.fabledsword.librarian.player

import android.os.SystemClock
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.fabledsword.librarian.api.BookDetail
import com.fabledsword.librarian.speaker.Speaker
import com.fabledsword.librarian.speaker.SpeakerFinder
import com.fabledsword.librarian.speaker.Speakers
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.combine
import javax.inject.Inject

/** The player screen's presses, one function each, sent to the phone or the speaker playing. */
@Suppress("TooManyFunctions")
@HiltViewModel
class PlayerViewModel
    @Inject
    constructor(
        private val player: PlayerController,
        private val sleepTimer: SleepTimer,
        private val silence: SilenceSkipping,
        /** Where the skip lengths are chosen and kept. */
        val skipLengths: SkipLengths,
        audioMarks: AudioMarks,
        private val finder: SpeakerFinder,
    ) : ViewModel() {
        /** The playing book's bookmarks, read when the list is opened. */
        val bookmarks = PlayerBookmarks(player, audioMarks, viewModelScope)

        val state: Flow<PlayerUiState> =
            combine(player.state, silence.on, skipLengths.skips) { ui, on, skips ->
                ui.copy(skipSilence = on, skips = skips)
            }

        /** The speakers on this network, as last looked for. */
        val speakers: StateFlow<Speakers> = finder.speakers

        fun lookForSpeakers() = finder.look()

        fun castTo(speaker: Speaker) = player.castTo(speaker)

        fun castToPhone() = player.castToPhone()

        val speakerVolume: Flow<Int?> = player.speakerVolume

        fun setSpeakerVolume(volume: Int) = player.setSpeakerVolume(volume)

        fun play(book: BookDetail) = player.play(book)

        fun play(editionId: String) = player.play(editionId)

        fun toggle() = player.toggle()

        fun seekTo(seconds: Double) = player.seekTo(seconds)

        fun skip(seconds: Double) {
            val (_, here) = player.here() ?: return
            player.seekTo(here + seconds)
        }

        fun previousChapter() {
            val (book, here) = player.here() ?: return
            player.seekTo(book.timeline.previousChapter(here))
        }

        fun nextChapter() {
            val (book, here) = player.here() ?: return
            player.seekTo(book.timeline.nextChapter(here))
        }

        fun setSpeed(speed: Float) = player.setSpeed(speed)

        /** Stops after [minutes]; zero turns the timer off. */
        fun sleep(minutes: Int) =
            sleepTimer.set(
                if (minutes > 0) {
                    Sleep.At(SystemClock.elapsedRealtime() + minutes * MINUTE_MS, minutes * MINUTE_MS)
                } else {
                    Sleep.Off
                },
            )

        fun skipSilence(on: Boolean) = silence.set(on)

        fun sleepAtChapterEnd() {
            val (book, here) = player.here() ?: return
            book.timeline.chapterAt(here)?.let { sleepTimer.set(Sleep.EndOfChapter(it.startSeconds)) }
        }

        private companion object {
            const val MINUTE_MS = 60_000L
        }
    }

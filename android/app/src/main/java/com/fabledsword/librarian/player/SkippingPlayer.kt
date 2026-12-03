package com.fabledsword.librarian.player

import androidx.annotation.OptIn
import androidx.media3.common.ForwardingSimpleBasePlayer
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.session.CommandButton
import com.google.common.util.concurrent.Futures
import com.google.common.util.concurrent.ListenableFuture

/**
 * The player as the session shows it: a book, not a playlist. Next and
 * previous — a Bluetooth button, a car's, the notification's — skip as the
 * screen's buttons do, by the lengths the reader chose ([skips]), never
 * to another track: a book's files are hours long, and the next one is not the
 * next song. Skips are in book time, so one crosses from one file into the
 * next; with no book open they move within the file.
 */
@OptIn(UnstableApi::class)
class SkippingPlayer(
    player: Player,
    private val skips: () -> Skips,
    private val book: () -> Listening?,
) : ForwardingSimpleBasePlayer(player) {
    /** The lengths changed: controllers are told the new increments. */
    fun skipsChanged() = invalidateState()

    // Next and previous are offered whenever skipping is, so a book of one file has them too.
    override fun getState(): State {
        val state = super.getState()
        val commands = state.availableCommands.buildUpon()
        if (state.availableCommands.contains(Player.COMMAND_SEEK_FORWARD)) {
            commands.addAll(Player.COMMAND_SEEK_TO_NEXT, Player.COMMAND_SEEK_TO_NEXT_MEDIA_ITEM)
        }
        if (state.availableCommands.contains(Player.COMMAND_SEEK_BACK)) {
            commands.addAll(Player.COMMAND_SEEK_TO_PREVIOUS, Player.COMMAND_SEEK_TO_PREVIOUS_MEDIA_ITEM)
        }
        val chosen = skips()
        return state
            .buildUpon()
            .setAvailableCommands(commands.build())
            .setSeekBackIncrementMs(chosen.back * MS_PER_SECOND.toLong())
            .setSeekForwardIncrementMs(chosen.forward * MS_PER_SECOND.toLong())
            .build()
    }

    override fun handleSeek(
        mediaItemIndex: Int,
        positionMs: Long,
        seekCommand: Int,
    ): ListenableFuture<*> {
        val by = skipFor(seekCommand, skips()) ?: return super.handleSeek(mediaItemIndex, positionMs, seekCommand)
        skipBy(player, book(), by)
        return Futures.immediateVoidFuture()
    }
}

/** Moves [player] [by] seconds through [book], from one file into the next; with no book open, within the file. */
fun skipBy(
    player: Player,
    book: Listening?,
    by: Double,
) {
    if (book == null) {
        player.seekTo((player.currentPosition + (by * MS_PER_SECOND).toLong()).coerceAtLeast(0))
    } else {
        val place = book.timeline.placeOf(bookSeconds(player, book) + by)
        player.seekTo(place.track, (place.offsetSeconds * MS_PER_SECOND).toLong())
    }
}

/**
 * The notification's, the lock screen's and the car's buttons either side of
 * play: back and on by the chosen lengths, drawn as such rather than as a
 * track skip. Media3 draws a numbered glyph for 5, 10, 15 and 30 seconds; any
 * other length has the plain one, and its name says how far.
 */
@OptIn(UnstableApi::class)
fun skipButtons(skips: Skips): List<CommandButton> =
    listOf(
        CommandButton
            .Builder(backIcon(skips.back))
            .setPlayerCommand(Player.COMMAND_SEEK_BACK)
            .setDisplayName("Back ${skips.back} seconds")
            .build(),
        CommandButton
            .Builder(forwardIcon(skips.forward))
            .setPlayerCommand(Player.COMMAND_SEEK_FORWARD)
            .setDisplayName("On ${skips.forward} seconds")
            .build(),
    )

@OptIn(UnstableApi::class)
private fun backIcon(seconds: Int): Int = BACK_ICONS[seconds] ?: CommandButton.ICON_SKIP_BACK

@OptIn(UnstableApi::class)
private fun forwardIcon(seconds: Int): Int = FORWARD_ICONS[seconds] ?: CommandButton.ICON_SKIP_FORWARD

// The lengths Media3 has a numbered glyph for.
@OptIn(UnstableApi::class)
private val BACK_ICONS =
    mapOf(
        5 to CommandButton.ICON_SKIP_BACK_5,
        10 to CommandButton.ICON_SKIP_BACK_10,
        15 to CommandButton.ICON_SKIP_BACK_15,
        30 to CommandButton.ICON_SKIP_BACK_30,
    )

@OptIn(UnstableApi::class)
private val FORWARD_ICONS =
    mapOf(
        5 to CommandButton.ICON_SKIP_FORWARD_5,
        10 to CommandButton.ICON_SKIP_FORWARD_10,
        15 to CommandButton.ICON_SKIP_FORWARD_15,
        30 to CommandButton.ICON_SKIP_FORWARD_30,
    )

/** How far a seek command moves through the book, in seconds, or null for one that goes to a place. */
fun skipFor(
    seekCommand: Int,
    skips: Skips,
): Double? =
    when (seekCommand) {
        in FORWARD -> skips.forward.toDouble()
        in BACK -> -skips.back.toDouble()
        else -> null
    }

private val FORWARD =
    setOf(Player.COMMAND_SEEK_TO_NEXT, Player.COMMAND_SEEK_TO_NEXT_MEDIA_ITEM, Player.COMMAND_SEEK_FORWARD)
private val BACK =
    setOf(Player.COMMAND_SEEK_TO_PREVIOUS, Player.COMMAND_SEEK_TO_PREVIOUS_MEDIA_ITEM, Player.COMMAND_SEEK_BACK)

private const val MS_PER_SECOND = 1000.0

package com.fabledsword.librarian.player

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.gestures.draggable
import androidx.compose.foundation.gestures.rememberDraggableState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.fabledsword.librarian.ui.Cover
import com.fabledsword.librarian.ui.Glyphs
import com.fabledsword.librarian.ui.clock

private val BAR = 80.dp
private val FILL = 4.dp
private val COVER = 48.dp
private const val COVER_PX = 144
private val TRANSPORT = 26.dp
private val SWIPE_UP = 200.dp

/**
 * Under every page while a book is open: how far through, as a slim line across
 * the top; the cover and what is playing, which open the player; and the
 * transport — for a book, back and on by the chosen lengths around play. A
 * flick up anywhere on the bar opens the player too.
 */
@Composable
fun MiniPlayer(
    state: PlayerUiState,
    open: () -> Unit,
    toggle: () -> Unit,
    skip: (Double) -> Unit,
) {
    val book = state.book ?: return
    val flick = with(LocalDensity.current) { SWIPE_UP.toPx() }
    Surface(
        modifier =
            Modifier
                .fillMaxWidth()
                .height(BAR)
                .draggable(
                    orientation = Orientation.Vertical,
                    state = rememberDraggableState { },
                    onDragStopped = { velocity -> if (velocity < -flick) open() },
                ),
        color = MaterialTheme.colorScheme.surface,
        tonalElevation = 4.dp,
    ) {
        Column {
            Fill(state.seconds, book.timeline.total)
            Row(
                modifier = Modifier.weight(1f).fillMaxWidth().padding(horizontal = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Row(
                    modifier = Modifier.weight(1f).clickable(onClick = open),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Cover(book.coverUrl, COVER_PX, Modifier.size(COVER))
                    Playing(book, state.seconds, Modifier.weight(1f))
                }
                Press(Glyphs.Rewind, "Back ${state.skips.back} seconds", TRANSPORT) {
                    skip(-state.skips.back.toDouble())
                }
                Press(
                    if (state.playing) Glyphs.Pause else Glyphs.Play,
                    if (state.playing) "Pause" else "Play",
                    TRANSPORT,
                    onClick = toggle,
                )
                Press(Glyphs.Forward, "On ${state.skips.forward} seconds", TRANSPORT) {
                    skip(state.skips.forward.toDouble())
                }
            }
        }
    }
}

/** How far through the book: a line, not a control — scrubbing is the player's. */
@Composable
private fun Fill(
    seconds: Double,
    total: Double,
) {
    val fraction = if (total > 0) (seconds / total).toFloat().coerceIn(0f, 1f) else 0f
    Box(Modifier.fillMaxWidth().height(FILL).background(MaterialTheme.colorScheme.surfaceVariant)) {
        Box(Modifier.fillMaxHeight().fillMaxWidth(fraction).background(MaterialTheme.colorScheme.primary))
    }
}

/** The book's title, and the chapter playing, or the time where there are none. */
@Composable
private fun Playing(
    book: Listening,
    seconds: Double,
    modifier: Modifier,
) {
    Column(modifier) {
        Text(
            book.title,
            style = MaterialTheme.typography.titleSmall,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Text(
            book.timeline
                .chapterAt(seconds)
                ?.title
                ?.takeIf { it.isNotBlank() }
                ?: clock(seconds),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

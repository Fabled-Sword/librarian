package com.fabledsword.librarian.player

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Slider
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.fabledsword.librarian.speaker.MAX_VOLUME
import com.fabledsword.librarian.ui.Glyphs
import com.fabledsword.librarian.ui.clock
import kotlin.math.roundToInt

// The player's controls, shared by the full player and the mini player.

private val SCRUB_TRACK = 4.dp
private val SCRUB_THUMB_WIDTH = 4.dp
private val SCRUB_THUMB_HEIGHT = 18.dp
private val VOLUME_GLYPH = 18.dp

/**
 * The whole book, with the thumb following a drag and seeking only when it is
 * let go: a thin line and a narrow upright thumb, a tool and not a pill.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun Scrubber(
    seconds: Double,
    total: Double,
    seek: (Double) -> Unit,
) {
    var dragging by remember { mutableStateOf<Float?>(null) }
    val shown = dragging?.toDouble() ?: seconds
    val span = total.toFloat().coerceAtLeast(1f)
    val fraction = (shown.toFloat() / span).coerceIn(0f, 1f)
    Column(Modifier.fillMaxWidth()) {
        Slider(
            value = shown.toFloat(),
            onValueChange = { dragging = it },
            onValueChangeFinished = {
                dragging?.let { seek(it.toDouble()) }
                dragging = null
            },
            valueRange = 0f..span,
            thumb = { ScrubThumb() },
            track = { ScrubTrack(fraction) },
        )
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            Text(clock(shown), style = MaterialTheme.typography.labelSmall)
            Text("−" + clock(total - shown), style = MaterialTheme.typography.labelSmall)
        }
    }
}

/**
 * How loud [speaker] plays, drawn as the scrubber is. Unlike the scrubber it
 * acts while it is dragged, because the reader is listening for where to stop.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SpeakerVolume(
    volume: Int,
    speaker: String,
    set: (Int) -> Unit,
) {
    var dragging by remember { mutableStateOf<Float?>(null) }
    val shown = dragging ?: volume.toFloat()
    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Icon(
            Glyphs.Volume,
            contentDescription = null,
            tint = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.size(VOLUME_GLYPH),
        )
        Slider(
            value = shown,
            onValueChange = {
                dragging = it
                set(it.roundToInt())
            },
            onValueChangeFinished = { dragging = null },
            valueRange = 0f..MAX_VOLUME.toFloat(),
            thumb = { ScrubThumb() },
            track = { ScrubTrack(shown / MAX_VOLUME) },
            modifier = Modifier.weight(1f).semantics { contentDescription = "Volume on $speaker" },
        )
    }
}

@Composable
private fun ScrubThumb() {
    Box(
        Modifier
            .size(SCRUB_THUMB_WIDTH, SCRUB_THUMB_HEIGHT)
            .clip(CircleShape)
            .background(MaterialTheme.colorScheme.primary),
    )
}

@Composable
private fun ScrubTrack(fraction: Float) {
    Box(Modifier.fillMaxWidth().height(SCRUB_TRACK)) {
        Box(
            Modifier
                .matchParentSize()
                .clip(RoundedCornerShape(2.dp))
                .background(MaterialTheme.colorScheme.surfaceVariant),
        )
        Box(
            Modifier
                .fillMaxWidth(fraction)
                .fillMaxHeight()
                .clip(RoundedCornerShape(2.dp))
                .background(MaterialTheme.colorScheme.primary),
        )
    }
}

/** An icon button at [size], named for a screen reader. */
@Composable
fun Press(
    glyph: ImageVector,
    label: String,
    size: Dp,
    tint: Color = MaterialTheme.colorScheme.onSurface,
    onClick: () -> Unit,
) {
    IconButton(
        onClick = onClick,
        modifier = Modifier.size(size + 12.dp).semantics { contentDescription = label },
    ) {
        Icon(glyph, contentDescription = null, tint = tint, modifier = Modifier.size(size))
    }
}

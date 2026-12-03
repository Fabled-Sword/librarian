package com.fabledsword.librarian.player

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.fabledsword.librarian.speaker.Speaker
import com.fabledsword.librarian.ui.Glyphs

private val LIST_MAX = 400.dp
private val ROW_GLYPH = 24.dp
private val CHIP_GLYPH = 16.dp
private val CHIP_CHEVRON = 14.dp

/**
 * Where the book plays: a chip naming
 * the output in use, between the player's buttons and its scrubber. A press
 * opens [OutputSheet].
 */
@Composable
internal fun OutputChip(
    speaker: String?,
    onClick: () -> Unit,
) {
    val name = speaker ?: "This phone"
    Surface(
        onClick = onClick,
        shape = MaterialTheme.shapes.medium,
        color = MaterialTheme.colorScheme.surfaceVariant,
        modifier = Modifier.semantics { contentDescription = "Playing on $name. Choose where the book plays" },
    ) {
        Row(
            modifier = Modifier.padding(horizontal = 12.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            val tint =
                if (speaker != null) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant
            Icon(
                if (speaker != null) Glyphs.Speaker else Glyphs.Phone,
                contentDescription = null,
                tint = tint,
                modifier = Modifier.size(CHIP_GLYPH),
            )
            Text(
                name,
                style = MaterialTheme.typography.labelLarge,
                color = tint,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Icon(
                Glyphs.Down,
                contentDescription = null,
                tint = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.size(CHIP_CHEVRON),
            )
        }
    }
}

/**
 * The outputs: this phone, and each speaker on the same Wi-Fi — a Sonos room,
 * or any UPnP renderer — with the one in use checked. Opening it looks for
 * speakers again; the ones already heard are listed meanwhile, and a speaker
 * appears as it answers.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun OutputSheet(
    state: PlayerUiState,
    model: PlayerViewModel,
    dismiss: () -> Unit,
) {
    val speakers by model.speakers.collectAsStateWithLifecycle()
    LaunchedEffect(Unit) { model.lookForSpeakers() }
    ModalBottomSheet(onDismissRequest = dismiss) {
        Column(
            modifier = Modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, bottom = 16.dp),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    "Output",
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onSurface,
                    modifier = Modifier.weight(1f).padding(vertical = 8.dp),
                )
                if (speakers.looking) CircularProgressIndicator(modifier = Modifier.size(20.dp), strokeWidth = 2.dp)
            }
            LazyColumn(
                modifier = Modifier.fillMaxWidth().heightIn(max = LIST_MAX),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                item(key = "phone") {
                    Output(Glyphs.Phone, "This phone", "Phone speaker", chosen = state.speaker == null) {
                        if (state.speaker != null) model.castToPhone()
                        dismiss()
                    }
                }
                items(speakers.found, key = { it.id }) { speaker ->
                    Output(Glyphs.Speaker, speaker.name, detail(speaker), chosen = state.speaker == speaker.name) {
                        if (state.speaker != speaker.name) model.castTo(speaker)
                        dismiss()
                    }
                }
            }
            if (speakers.looked && !speakers.looking && speakers.found.isEmpty()) {
                Text(
                    "No speakers answered. Your router may be blocking multicast discovery.",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.padding(vertical = 12.dp),
                )
            }
        }
    }
}

/** One output: its glyph, its name over what it is, and whether it is the one in use. */
@Composable
private fun Output(
    glyph: ImageVector,
    name: String,
    detail: String,
    chosen: Boolean,
    onClick: () -> Unit,
) {
    val tint = if (chosen) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant
    Surface(onClick = onClick, color = MaterialTheme.colorScheme.surface, modifier = Modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier.fillMaxWidth().padding(vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Icon(glyph, contentDescription = null, tint = tint, modifier = Modifier.size(ROW_GLYPH))
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    name,
                    style = MaterialTheme.typography.bodyLarge,
                    color = MaterialTheme.colorScheme.onSurface,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    detail,
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Icon(
                if (chosen) Glyphs.Chosen else Glyphs.Unchosen,
                contentDescription = if (chosen) "In use" else null,
                tint = tint,
                modifier = Modifier.size(ROW_GLYPH),
            )
        }
    }
}

/** What a speaker is, under its name: "Sonos One", or the maker of anything else. */
private fun detail(speaker: Speaker): String =
    speaker.model
        .ifBlank { speaker.manufacturer }
        .takeIf { it.isNotBlank() && it != speaker.name }
        ?: "Speaker"

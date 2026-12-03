package com.fabledsword.librarian.player

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.fabledsword.librarian.api.Bookmark
import com.fabledsword.librarian.ui.Glyphs
import com.fabledsword.librarian.ui.clock
import com.fabledsword.librarian.ui.uniqueItems

// The player's sheets for what is set once and gone back to: bookmarks
// and skip lengths.

/**
 * The places marked in this book: this one marked at a touch, any
 * one gone back to, or taken away. The same list the web keeps.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun BookmarksSheet(
    state: PlayerUiState,
    model: PlayerViewModel,
    dismiss: () -> Unit,
) {
    val marks by model.bookmarks.marks.collectAsStateWithLifecycle()
    ModalBottomSheet(onDismissRequest = dismiss) {
        Row(
            modifier = Modifier.fillMaxWidth().padding(start = 24.dp, end = 12.dp, top = 8.dp, bottom = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("Bookmarks", style = MaterialTheme.typography.titleMedium, modifier = Modifier.weight(1f))
            TextButton(onClick = model.bookmarks::mark) { Text("Mark ${clock(state.seconds)}") }
        }
        val said =
            when {
                marks.failed -> "The bookmarks could not be read, here or on the server."
                !marks.loaded -> null
                marks.marks.isEmpty() -> "Nothing marked in this book yet."
                else -> null
            }
        if (said != null) {
            Text(
                said,
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(horizontal = 24.dp, vertical = 12.dp),
            )
        }
        LazyColumn(modifier = Modifier.padding(bottom = 16.dp)) {
            uniqueItems(marks.marks, { it.id }) { mark ->
                BookmarkRow(mark, seek = {
                    mark.at?.let(model::seekTo)
                    dismiss()
                }) { model.bookmarks.unmark(mark) }
            }
        }
    }
}

@Composable
private fun BookmarkRow(
    mark: Bookmark,
    seek: () -> Unit,
    remove: () -> Unit,
) {
    val at = clock(mark.at ?: 0.0)
    Row(
        modifier = Modifier.fillMaxWidth().clickable(onClick = seek).padding(start = 24.dp, end = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(
            mark.label.ifBlank { at },
            style = MaterialTheme.typography.bodyLarge,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
        Text(at, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        IconButton(onClick = remove) {
            Icon(Glyphs.Remove, contentDescription = "Remove the bookmark at $at")
        }
    }
}

/** How far back and how far on, each chosen from the same lengths. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun SkipSheet(
    skips: Skips,
    choose: (Skips) -> Unit,
    dismiss: () -> Unit,
) {
    ModalBottomSheet(onDismissRequest = dismiss) {
        Column(
            modifier = Modifier.padding(horizontal = 24.dp).padding(bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text("Skip lengths", style = MaterialTheme.typography.titleMedium)
            SkipChoices("Back", skips.back) { choose(skips.copy(back = it)) }
            SkipChoices("On", skips.forward) { choose(skips.copy(forward = it)) }
        }
    }
}

@Composable
private fun SkipChoices(
    caption: String,
    chosen: Int,
    choose: (Int) -> Unit,
) {
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text(caption, style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.onSurfaceVariant)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            for (seconds in SKIP_CHOICES) {
                FilterChip(
                    selected = seconds == chosen,
                    onClick = { choose(seconds) },
                    label = { Text("$seconds s") },
                    modifier = Modifier.semantics { contentDescription = "$caption $seconds seconds" },
                )
            }
        }
    }
}

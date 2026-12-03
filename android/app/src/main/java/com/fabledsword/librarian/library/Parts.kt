package com.fabledsword.librarian.library

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.fabledsword.librarian.ui.Mark
import com.fabledsword.librarian.ui.uniqueItems

/** Audiobook covers are square; ebook covers are a page. */
fun coverHeight(
    format: String,
    width: Dp,
): Dp = if (format == "audiobook") width else width * PAGE_ASPECT

private const val PAGE_ASPECT = 1.5f

/** What a page shows for each state of its [load]. */
@Composable
fun <T> Loaded(
    load: Load<T>,
    retry: () -> Unit,
    content: @Composable (T) -> Unit,
) {
    when (load) {
        Load.Loading ->
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { CircularProgressIndicator() }
        is Load.Failed -> Problem(load.message, retry)
        is Load.Ready -> content(load.value)
    }
}

@Composable
fun Problem(
    message: String,
    retry: () -> Unit,
) {
    Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(message, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.error)
        OutlinedButton(onClick = retry) { Text("Try again") }
    }
}

/** A page's top line: the way back, and the title. A page with no way back is the first, and carries the mark. */
@Composable
fun TopLine(
    title: String,
    back: (() -> Unit)?,
    actions: @Composable () -> Unit = {},
) {
    Row(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (back != null) TextButton(onClick = back) { Text("Back") } else Mark(Modifier.padding(start = 8.dp))
        Text(
            title,
            style = MaterialTheme.typography.titleLarge,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f).padding(horizontal = 8.dp),
        )
        actions()
    }
}

/** A titled row of tiles. Not drawn at all when it has nothing in it, as on the web. */
@Composable
fun <T> Shelf(
    title: String,
    items: List<T>,
    key: (T) -> String,
    tile: @Composable (T) -> Unit,
) {
    if (items.isEmpty()) return
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(title, style = MaterialTheme.typography.titleMedium, modifier = Modifier.padding(horizontal = 16.dp))
        LazyRow(
            horizontalArrangement = Arrangement.spacedBy(12.dp),
            contentPadding = PaddingValues(horizontal = 16.dp),
        ) {
            uniqueItems(items, key) { tile(it) }
        }
    }
}

/** An icon in a page's top line, named for a screen reader. */
@Composable
fun BarButton(
    glyph: ImageVector,
    label: String,
    onClick: () -> Unit,
) {
    IconButton(onClick = onClick, modifier = Modifier.semantics { contentDescription = label }) {
        Icon(glyph, contentDescription = null)
    }
}

/** A row in a list: a title, a line under it, and where tapping goes, when it goes anywhere. */
@Composable
fun ListRow(
    title: String,
    line: String,
    onClick: (() -> Unit)?,
) {
    val tap = if (onClick != null) Modifier.clickable(onClick = onClick) else Modifier
    Column(tap.fillMaxWidth().padding(horizontal = 16.dp, vertical = 10.dp)) {
        Text(title, style = MaterialTheme.typography.bodyLarge, maxLines = 2, overflow = TextOverflow.Ellipsis)
        if (line.isNotEmpty()) {
            Text(line, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

@Composable
fun SectionTitle(title: String) {
    Text(
        title,
        style = MaterialTheme.typography.titleMedium,
        modifier = Modifier.padding(start = 16.dp, end = 16.dp, top = 16.dp, bottom = 4.dp),
    )
}

/** A series' name over its books, quieter than the section it sits in. */
@Composable
fun SeriesHeading(name: String) {
    Text(
        name,
        style = MaterialTheme.typography.labelLarge,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(start = 16.dp, end = 16.dp, top = 12.dp, bottom = 2.dp),
    )
}

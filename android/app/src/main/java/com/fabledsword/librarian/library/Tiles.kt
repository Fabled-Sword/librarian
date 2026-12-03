package com.fabledsword.librarian.library

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.material3.FilledIconButton
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.fabledsword.librarian.api.Book
import com.fabledsword.librarian.ui.Cover
import com.fabledsword.librarian.ui.Glyphs
import com.fabledsword.librarian.ui.throughFraction

/**
 * The width a shelf tile is drawn at, and the pixels its cover is decoded to.
 * Big enough to hit without aiming; two and a half to a phone's width.
 */
private val TILE_WIDTH = 144.dp
private const val TILE_COVER_PX = 432
private val TILE_ACTION = 44.dp
private val TILE_ACTION_GLYPH = 22.dp
private const val ABSENT_ALPHA = 0.45f

/**
 * How a shelf starts a book without its page: [start] plays an audiobook or
 * opens an ebook in the reader, [toggle] pauses or resumes the one playing,
 * [playing] is its edition while it is actually playing.
 */
class Starter(
    val start: (Book) -> Unit,
    val toggle: () -> Unit,
    val playing: String? = null,
)

/** The button on a tile's cover: what it says to a screen reader, what it shows, and what it does. */
class TileAction(
    val label: String,
    val glyph: ImageVector,
    val onClick: () -> Unit,
)

/**
 * As the web's BookCard has it: an audiobook plays (pause, while it is the one
 * playing), anything else is read.
 */
fun tileAction(
    book: Book,
    starter: Starter,
): TileAction =
    when {
        book.format != "audiobook" -> TileAction("Read ${book.title}", Glyphs.Read) { starter.start(book) }
        starter.playing == book.id -> TileAction("Pause ${book.title}", Glyphs.Pause, starter.toggle)
        else -> TileAction("Play ${book.title}", Glyphs.Play) { starter.start(book) }
    }

/** A book on a shelf: its cover, its title, its author, and how far through when it is under way. */
@Composable
fun BookTile(
    book: Book,
    open: (Book) -> Unit,
    starter: Starter? = null,
    line: String = book.authors.firstOrNull().orEmpty(),
) {
    Tile(
        cover = book.coverUrl,
        format = book.format,
        title = book.title,
        line = line,
        progress = book.progress,
        onClick = { open(book) },
        action = starter?.let { tileAction(book, it) },
    )
}

@Composable
fun Tile(
    cover: String?,
    format: String,
    title: String,
    line: String,
    progress: Double? = null,
    onClick: (() -> Unit)? = null,
    action: TileAction? = null,
    /** Not on the shelf: the catalogue's book, drawn faded as the web draws it. */
    absent: Boolean = false,
) {
    val tap = if (onClick != null) Modifier.clickable(onClick = onClick) else Modifier
    Column(modifier = tap.width(TILE_WIDTH), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Box {
            val faded = if (absent) Modifier.alpha(ABSENT_ALPHA) else Modifier
            Cover(cover, TILE_COVER_PX, faded.size(TILE_WIDTH, coverHeight(format, TILE_WIDTH)))
            action?.let { CoverAction(it, Modifier.align(Alignment.BottomStart).padding(6.dp)) }
        }
        if (progress != null && progress > 0) {
            LinearProgressIndicator(
                progress = { throughFraction(progress) },
                modifier = Modifier.fillMaxWidth().height(3.dp),
            )
        }
        Text(title, style = MaterialTheme.typography.bodyMedium, maxLines = 2, overflow = TextOverflow.Ellipsis)
        if (line.isNotEmpty()) {
            Text(
                line,
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

/** The round button on a cover, in the accent as the web's is, its own press and not the tile's. */
@Composable
fun CoverAction(
    action: TileAction,
    modifier: Modifier = Modifier,
) {
    FilledIconButton(
        onClick = action.onClick,
        modifier = modifier.size(TILE_ACTION).semantics { contentDescription = action.label },
    ) {
        Icon(action.glyph, contentDescription = null, modifier = Modifier.size(TILE_ACTION_GLYPH))
    }
}

/** A book in a list: its cover, its title and a line, its page on tap, and the same button a shelf tile has. */
@Composable
fun BookListRow(
    book: Book,
    title: String,
    line: String,
    open: () -> Unit,
    starter: Starter,
) {
    Row(
        modifier = Modifier.fillMaxWidth().clickable(onClick = open).padding(horizontal = 16.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Cover(book.coverUrl, ROW_COVER_PX, Modifier.size(ROW_COVER, coverHeight(book.format, ROW_COVER)))
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.bodyLarge, maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (line.isNotEmpty()) {
                Text(
                    line,
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }
        CoverAction(tileAction(book, starter))
    }
}

/**
 * A place in a series the reader has no book at: its cover dimmed and the
 * words saying so, with nothing to press.
 */
@Composable
fun GapRow(
    title: String,
    coverUrl: String?,
) {
    Row(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Cover(coverUrl, ROW_COVER_PX, Modifier.size(ROW_COVER, coverHeight("ebook", ROW_COVER)).alpha(GAP_ALPHA))
        Column(Modifier.weight(1f)) {
            Text(
                title,
                style = MaterialTheme.typography.bodyLarge,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                "Not in your library",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

private const val GAP_ALPHA = 0.45f

private val ROW_COVER = 56.dp
private const val ROW_COVER_PX = 168

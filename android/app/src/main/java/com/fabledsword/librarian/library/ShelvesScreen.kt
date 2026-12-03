package com.fabledsword.librarian.library

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.fabledsword.librarian.api.Book
import com.fabledsword.librarian.api.Library
import com.fabledsword.librarian.api.UpNext
import com.fabledsword.librarian.nav.Route
import com.fabledsword.librarian.ui.Glyphs
import com.fabledsword.librarian.ui.Refreshing
import com.fabledsword.librarian.ui.mediumLabel
import com.fabledsword.librarian.ui.uniqueItems
import com.fabledsword.librarian.update.UpdateNotices
import com.fabledsword.librarian.update.UpdateViewModel

/**
 * Home: a page for starting to read, as the web's is. The open library's
 * chips, then its shelves in the web's order; a shelf with nothing in it is
 * not drawn. A newer app is told of at the foot of the page. The whole shelf
 * is browsed in the Library, a button away.
 */
@Composable
fun ShelvesScreen(
    go: (Route) -> Unit,
    /** The account menu's button, at the end of the bar. */
    account: @Composable () -> Unit,
    starter: Starter,
    model: LibraryViewModel = viewModel(),
    updates: UpdateViewModel = viewModel(),
) {
    val state by model.state.collectAsStateWithLifecycle()
    val refreshing by model.refreshing.collectAsStateWithLifecycle()
    Box(Modifier.fillMaxSize()) {
        Column {
            TopLine(title = "Home", back = null) {
                BarButton(Glyphs.Library, "Library") { go(Route.Library) }
                // Reachable with no server: what is kept plays and reads offline.
                BarButton(Glyphs.Search, "Search") { go(Route.Search) }
                BarButton(Glyphs.Downloads, "Downloads") { go(Route.Downloads) }
                account()
            }
            // A pull, or every few minutes, asks for the shelves and the app's update again.
            Refreshing(refreshing, {
                model.refresh()
                updates.check()
            }) {
                Loaded(state.libraries, model::reload) { libraries ->
                    LazyColumn(
                        verticalArrangement = Arrangement.spacedBy(20.dp),
                        contentPadding = PaddingValues(bottom = 24.dp),
                    ) {
                        if (libraries.size > 1) {
                            item { Chips(libraries, state.open, model::choose) }
                        }
                        item { Shelves(state, model::reload, go, starter) }
                    }
                }
            }
        }
        UpdateNotices(updates)
    }
}

@Composable
private fun Chips(
    libraries: List<Library>,
    open: Library?,
    choose: (Library) -> Unit,
) {
    LazyRow(
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        contentPadding = PaddingValues(horizontal = 16.dp),
    ) {
        uniqueItems(libraries, { it.id }) { library ->
            FilterChip(selected = library == open, onClick = { choose(library) }, label = { Text(library.name) })
        }
    }
}

@Composable
private fun Shelves(
    state: LibraryUiState,
    retry: () -> Unit,
    go: (Route) -> Unit,
    starter: Starter,
) {
    val open = state.open
    if (open == null) {
        Empty("You have no libraries yet. An administrator adds them on the web.")
        return
    }
    Loaded(state.shelves, retry) { shelves ->
        Column(verticalArrangement = Arrangement.spacedBy(20.dp)) {
            shelves.problem?.let { Problem(it, retry) }
            if (shelves.isEmpty && shelves.problem == null) {
                Empty("Nothing to start on in ${mediumLabel(open.format, many = true).lowercase()} yet.")
            }
            val book = { b: Book -> go(Route.Book(b.id)) }
            Shelf("Continuing", shelves.continuing, { it.id }) { BookTile(it, book, starter) }
            Shelf("Up next", shelves.upNext, upNextKey) { next ->
                val where = "${next.series.name} ${next.position}".trim()
                val held = next.book
                if (held != null) {
                    BookTile(held, book, starter, line = where)
                } else {
                    // Only the catalogue's: its series, where the books around it are.
                    Tile(
                        cover = next.coverUrl,
                        format = open.format,
                        title = next.title,
                        line = "$where · not here yet",
                        onClick = { go(Route.Series(next.series.id, next.series.name, open.format)) },
                        absent = true,
                    )
                }
            }
            Shelf("New arrivals", shelves.newArrivals, { it.id }) { BookTile(it, book, starter) }
            Shelf("Series", shelves.series, { it.id }) { series ->
                Tile(
                    cover = series.next?.coverUrl,
                    format = open.format,
                    title = series.name,
                    line = series.author?.name.orEmpty(),
                    onClick = { go(Route.Series(series.id, series.name, open.format)) },
                    // The book to pick up next, started from the shelf.
                    action = series.next?.let { tileAction(it, starter) },
                )
            }
            Shelf("Suggestions", shelves.suggestions, { it.id }) { BookTile(it, book, starter) }
        }
    }
}

/**
 * An Up next card is one per series, so the series is its key, as on the web:
 * one book can be next in two series at once, and keyed by the book it was
 * there twice, which Compose refuses at launch.
 */
internal val upNextKey: (UpNext) -> String = { it.series.id }

@Composable
fun Empty(message: String) {
    Text(
        message,
        style = MaterialTheme.typography.bodyMedium,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(horizontal = 16.dp),
    )
}

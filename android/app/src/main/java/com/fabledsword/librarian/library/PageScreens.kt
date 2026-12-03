package com.fabledsword.librarian.library

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.fabledsword.librarian.api.AuthorBook
import com.fabledsword.librarian.api.BookDetail
import com.fabledsword.librarian.api.SeriesDetail
import com.fabledsword.librarian.api.SeriesPlace
import com.fabledsword.librarian.nav.Route
import com.fabledsword.librarian.ui.Cover
import com.fabledsword.librarian.ui.Refreshing
import com.fabledsword.librarian.ui.count
import com.fabledsword.librarian.ui.joinNames
import com.fabledsword.librarian.ui.mediumLabel
import com.fabledsword.librarian.ui.uniqueItems

private val COVER_WIDTH = 160.dp
private const val COVER_PX = 480
private val PORTRAIT = 96.dp
private const val PORTRAIT_PX = 288

@Composable
fun BookScreen(
    route: Route.Book,
    go: (Route) -> Unit,
    back: () -> Unit,
    play: (BookDetail) -> Unit,
) {
    val model: BookViewModel = viewModel(key = "book:${route.id}")
    LaunchedEffect(route.id) { model.open(route.id) }
    val state by model.state.collectAsStateWithLifecycle()
    val refreshing by model.refreshing.collectAsStateWithLifecycle()
    Column {
        TopLine(title = (state as? Load.Ready)?.value?.title.orEmpty(), back = back)
        Refreshing(refreshing, model::refresh) {
            Loaded(state, model::reload) { book -> BookPage(book, model, go, play) }
        }
    }
}

@Composable
private fun BookPage(
    book: BookDetail,
    model: BookViewModel,
    go: (Route) -> Unit,
    play: (BookDetail) -> Unit,
) {
    LazyColumn(
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            Cover(book.coverUrl, COVER_PX, Modifier.size(COVER_WIDTH, coverHeight(book.format, COVER_WIDTH)))
        }
        item {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text(book.title, style = MaterialTheme.typography.headlineSmall)
                book.subtitle?.takeIf { it.isNotBlank() }?.let {
                    Text(it, style = MaterialTheme.typography.titleMedium)
                }
                Text(
                    facts(book),
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }
        item { Reading(book, model, play) }
        uniqueItems(book.authorLinks, { "a:${it.id}" }) { author ->
            Link("By ${author.name}") { go(Route.Author(author.id, author.name)) }
        }
        if (book.narratorLinks.isNotEmpty()) {
            uniqueItems(book.narratorLinks, { "n:${it.id}" }) { narrator ->
                Link("Read by ${narrator.name}") { go(Route.Narrator(narrator.id, narrator.name)) }
            }
        } else if (book.narrators.isNotEmpty()) {
            item { Text("Read by ${joinNames(book.narrators)}", style = MaterialTheme.typography.bodyMedium) }
        }
        uniqueItems(book.series, seriesPlaceKey) { place ->
            val name = place.name.ifBlank { "the series" }
            val label = if (place.position.isNotBlank()) "Book ${place.position} of $name" else "In $name"
            Link(label) { go(Route.Series(place.id, place.name, book.format)) }
        }
        uniqueItems(book.copies, { "c:${it.id}" }) { copy ->
            Link("Also as an ${mediumLabel(copy.format).lowercase()}") { go(Route.Book(copy.id)) }
        }
        book.description?.takeIf { it.isNotBlank() }?.let {
            item { Text(it, style = MaterialTheme.typography.bodyMedium) }
        }
    }
}

@Composable
private fun Link(
    text: String,
    onClick: () -> Unit,
) {
    Text(
        text,
        style = MaterialTheme.typography.bodyLarge,
        color = MaterialTheme.colorScheme.primary,
        modifier = Modifier.fillMaxWidth().clickable(onClick = onClick).padding(vertical = 6.dp),
    )
}

@Composable
fun AuthorScreen(
    route: Route.Author,
    go: (Route) -> Unit,
    back: () -> Unit,
) {
    val model: AuthorViewModel = viewModel(key = "author:${route.id}")
    LaunchedEffect(route.id) { model.open(route.id) }
    PersonPage(route.name, model, go, back)
}

/** A narrator's page: the books they read, as an author's page draws an author's. */
@Composable
fun NarratorScreen(
    route: Route.Narrator,
    go: (Route) -> Unit,
    back: () -> Unit,
) {
    val model: NarratorViewModel = viewModel(key = "narrator:${route.id}")
    LaunchedEffect(route.id) { model.open(route.id) }
    PersonPage(route.name, model, go, back)
}

/** A person and their books on the shelf, by format, then by series. */
@Composable
private fun PersonPage(
    name: String,
    model: PageViewModel<AuthorPage>,
    go: (Route) -> Unit,
    back: () -> Unit,
) {
    val state by model.state.collectAsStateWithLifecycle()
    val refreshing by model.refreshing.collectAsStateWithLifecycle()
    Column {
        TopLine(title = name, back = back)
        Refreshing(refreshing, model::refresh) {
            Loaded(state, model::reload) { page ->
                LazyColumn(contentPadding = PaddingValues(bottom = 24.dp)) {
                    item { AuthorHeader(page) }
                    for (section in authorSections(page.books)) {
                        item(key = "h:${section.title}") { SectionTitle("${section.title} · ${section.size}") }
                        for (block in section.blocks) {
                            // "In no series" only under a series: on its own it labels nothing.
                            if (block.name.isNotEmpty() || section.blocks.size > 1) {
                                item(key = "s:${section.title}:${block.name}") {
                                    SeriesHeading(block.name.ifEmpty { "In no series" })
                                }
                            }
                            uniqueItems(block.books, { "${section.title}:${it.id}" }) { book ->
                                AuthorBookRow(book, go)
                            }
                        }
                    }
                }
            }
        }
    }
}

/**
 * A book's place in a series is the series AND the position: a collection can
 * hold two places in one series (Book 1 and Book 2), and keyed by the series
 * alone the second place took the first's key.
 */
internal val seriesPlaceKey: (SeriesPlace) -> String = { "s:${it.id}:${it.position}" }

/** The author's portrait, and how much of them is on the shelf. */
@Composable
private fun AuthorHeader(page: AuthorPage) {
    val author = page.author
    Row(modifier = Modifier.padding(16.dp), horizontalArrangement = Arrangement.spacedBy(16.dp)) {
        Cover(author.portrait, PORTRAIT_PX, Modifier.size(PORTRAIT))
        Column(Modifier.weight(1f)) {
            Text(author.name, style = MaterialTheme.typography.headlineSmall)
            Text(
                "${count(author.books, "book")} on your shelf",
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

/** One of the author's books, opening its copy on the shelf. */
@Composable
private fun AuthorBookRow(
    book: AuthorBook,
    go: (Route) -> Unit,
) {
    val edition = book.editionId
    val open: (() -> Unit)? = edition?.let { { go(Route.Book(it)) } }
    ListRow(title = book.title, line = authorBookLine(book), onClick = open)
}

@Composable
fun SeriesScreen(
    route: Route.Series,
    go: (Route) -> Unit,
    back: () -> Unit,
    starter: Starter,
) {
    val model: SeriesViewModel = viewModel(key = "series:${route.id}")
    LaunchedEffect(route.id) { model.open(route.id) }
    val state by model.state.collectAsStateWithLifecycle()
    val refreshing by model.refreshing.collectAsStateWithLifecycle()
    Column {
        TopLine(title = route.name.ifBlank { "Series" }, back = back)
        Refreshing(refreshing, model::refresh) {
            Loaded(state, model::reload) { series ->
                LazyColumn(contentPadding = PaddingValues(bottom = 24.dp)) {
                    item { SeriesHeader(series, route.format, go) }
                    uniqueItems(series.volumes, { "v:${it.workId}:${it.position}" }) { volume ->
                        val lead = leadCopy(volume, route.format)
                        if (volume.absent) {
                            GapRow(volumeTitle(volume), volume.coverUrl)
                        } else if (lead == null) {
                            ListRow(volumeTitle(volume), volumeLine(volume, null), onClick = null)
                        } else {
                            BookListRow(
                                book = lead.asBook(),
                                title = volumeTitle(volume),
                                line = volumeLine(volume, lead),
                                open = { go(Route.Book(lead.id)) },
                                starter = starter,
                            )
                        }
                    }
                }
            }
        }
    }
}

/** Who wrote the series, where the reader carries on, and the series its books are also in. */
@Composable
private fun SeriesHeader(
    series: SeriesDetail,
    format: String,
    go: (Route) -> Unit,
) {
    Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text(
            seriesCount(series),
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        series.author?.let { author -> Link("By ${author.name}") { go(Route.Author(author.id, author.name)) } }
        val next = series.next
        val copy = next?.let { leadCopy(it, format) }
        if (next != null && copy != null) {
            Link("${seriesVerb(series)}: ${next.title}") { go(Route.Book(copy.id)) }
        }
        for (other in series.alsoIn) {
            Link("Also part of ${other.name}") { go(Route.Series(other.id, other.name, format)) }
        }
    }
}

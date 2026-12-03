package com.fabledsword.librarian.library

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.FilterChip
import androidx.compose.material3.PrimaryTabRow
import androidx.compose.material3.Tab
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.fabledsword.librarian.nav.Route
import com.fabledsword.librarian.ui.count
import com.fabledsword.librarian.ui.joinNames
import com.fabledsword.librarian.ui.uniqueItems

/** The Library's tabs, in the web's order: each a way into everything on the shelf. */
private enum class LibraryTab(
    val label: String,
) {
    Books("Books"),
    Authors("Authors"),
    Series("Series"),
    Narrators("Narrators"),
}

/**
 * The Library: the whole shelf, browsed by hand, as the web's is. A tab for
 * each way in; each name opens its own page, from which every other is a tap.
 * Books and series are the open library's, the one Home has open.
 */
@Composable
fun LibraryScreen(
    go: (Route) -> Unit,
    back: () -> Unit,
    libraryId: String?,
    starter: Starter,
) {
    var tab by rememberSaveable { mutableStateOf(LibraryTab.Books) }
    Column {
        TopLine(title = "Library", back = back)
        PrimaryTabRow(selectedTabIndex = tab.ordinal) {
            LibraryTab.entries.forEach { each ->
                Tab(selected = each == tab, onClick = { tab = each }, text = { Text(each.label) })
            }
        }
        when (tab) {
            LibraryTab.Books -> BooksTab(libraryId, go, starter)
            LibraryTab.Authors -> AuthorsTab(go)
            LibraryTab.Series -> SeriesTab(libraryId, go, starter)
            LibraryTab.Narrators -> NarratorsTab(go)
        }
    }
}

/** Every book in the open library, narrowed to where the reader stands with it and in the order chosen. */
@Composable
private fun BooksTab(
    libraryId: String?,
    go: (Route) -> Unit,
    starter: Starter,
    model: BooksViewModel = viewModel(),
) {
    if (libraryId == null) {
        Empty("You have no libraries yet. An administrator adds them on the web.")
        return
    }
    val asked by model.query.collectAsStateWithLifecycle()
    val query = asked?.takeIf { it.libraryId == libraryId } ?: BooksQuery(libraryId)
    LaunchedEffect(query) { model.show(query) }
    val state by model.state.collectAsStateWithLifecycle()
    Column {
        ChoiceRow(ShelfState.entries, query.state, { model.show(query.copy(state = it)) }) {
            SortMenu(query.sort, ShelfSort.entries) { model.show(query.copy(sort = it)) }
        }
        if (state.ended && state.items.isEmpty()) {
            Empty(if (query.state == ShelfState.All) "No books in this library yet." else "None here.")
            return@Column
        }
        LazyColumn(contentPadding = PaddingValues(vertical = 8.dp)) {
            uniqueItems(state.items, { it.id }) { book ->
                BookListRow(
                    book = book,
                    title = book.title,
                    line = joinNames(book.authors),
                    open = { go(Route.Book(book.id)) },
                    starter = starter,
                )
            }
            if (!state.ended) {
                item(key = "more") { MoreOf(state, model::more) }
            }
        }
    }
}

/** Every series in the open library, narrowed to where the reader stands with it and in the order chosen. */
@Composable
private fun SeriesTab(
    libraryId: String?,
    go: (Route) -> Unit,
    starter: Starter,
    model: SeriesTabViewModel = viewModel(),
) {
    if (libraryId == null) {
        Empty("You have no libraries yet. An administrator adds them on the web.")
        return
    }
    val asked by model.query.collectAsStateWithLifecycle()
    val query = asked?.takeIf { it.libraryId == libraryId } ?: SeriesQuery(libraryId)
    LaunchedEffect(query) { model.show(query) }
    val state by model.state.collectAsStateWithLifecycle()
    Column {
        ChoiceRow(SeriesState.entries, query.state, { model.show(query.copy(state = it)) }) {
            SortMenu(query.sort, SeriesSort.entries) { model.show(query.copy(sort = it)) }
        }
        if (state.ended && state.items.isEmpty()) {
            Empty(if (query.state == SeriesState.All) "No series in this library yet." else "None here.")
            return@Column
        }
        LazyColumn(contentPadding = PaddingValues(vertical = 8.dp)) {
            uniqueItems(state.items, { it.id }) { series ->
                val open = { go(Route.Series(series.id, series.name, series.next?.format.orEmpty())) }
                val line = listOfNotNull(series.author?.name, count(series.books, "book")).joinToString(" · ")
                val next = series.next
                if (next != null) {
                    // The cover is the book to pick up next, started from the row.
                    BookListRow(book = next, title = series.name, line = line, open = open, starter = starter)
                } else {
                    ListRow(series.name, line, onClick = open)
                }
            }
            if (!state.ended) {
                item(key = "more") { MoreOf(state, model::more) }
            }
        }
    }
}

/** A tab's filter chips, one pressed, with the tab's sort beside them. */
@Composable
private fun <T : Choice> ChoiceRow(
    entries: List<T>,
    chosen: T,
    choose: (T) -> Unit,
    sort: @Composable () -> Unit,
) {
    Row(
        modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp, top = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        LazyRow(Modifier.weight(1f), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            items(entries) { each ->
                FilterChip(selected = each == chosen, onClick = { choose(each) }, label = { Text(each.label) })
            }
        }
        sort()
    }
}

/** A tab's order, chosen from a menu under its name. */
@Composable
private fun <T : Choice> SortMenu(
    sort: T,
    entries: List<T>,
    choose: (T) -> Unit,
) {
    var open by remember { mutableStateOf(false) }
    Box {
        TextButton(onClick = { open = true }) { Text(sort.label) }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            entries.forEach { each ->
                DropdownMenuItem(
                    text = { Text(each.label) },
                    onClick = {
                        open = false
                        choose(each)
                    },
                )
            }
        }
    }
}

/** Every narrator on the shelf, alphabetically, loading as the list's end comes into view. */
@Composable
private fun NarratorsTab(
    go: (Route) -> Unit,
    model: NarratorsViewModel = viewModel(),
) {
    val state by model.state.collectAsStateWithLifecycle()
    if (state.ended && state.items.isEmpty()) {
        Empty("No audiobook on your shelf names who reads it yet.")
        return
    }
    LazyColumn(contentPadding = PaddingValues(vertical = 8.dp)) {
        uniqueItems(state.items, { it.id }) { narrator ->
            ListRow(narrator.name, "", onClick = { go(Route.Narrator(narrator.id, narrator.name)) })
        }
        if (!state.ended) {
            item(key = "more") { MoreOf(state, model::more) }
        }
    }
}

/** Every author on the shelf, alphabetically, the next page asked for as the list's end comes into view. */
@Composable
private fun AuthorsTab(
    go: (Route) -> Unit,
    model: AuthorsViewModel = viewModel(),
) {
    val state by model.state.collectAsStateWithLifecycle()
    if (state.ended && state.items.isEmpty()) {
        Empty("There are no books on your shelf yet.")
        return
    }
    LazyColumn(contentPadding = PaddingValues(vertical = 8.dp)) {
        uniqueItems(state.items, { it.id }) { author ->
            ListRow(author.name, "", onClick = { go(Route.Author(author.id, author.name)) })
        }
        if (!state.ended) {
            item(key = "more") { MoreOf(state, model::more) }
        }
    }
}

/**
 * The foot of a list that has more: drawing it asks for the next page, so the
 * list continues as it is scrolled. A page that did not come says why, with
 * the one button a list has: trying again.
 */
@Composable
private fun <T> MoreOf(
    state: PagedList<T>,
    more: () -> Unit,
) {
    val problem = state.problem
    if (problem != null) {
        Problem(problem, more)
        return
    }
    LaunchedEffect(state.items.size, state.next) { more() }
    Box(Modifier.fillMaxWidth().padding(16.dp), contentAlignment = Alignment.Center) {
        CircularProgressIndicator()
    }
}

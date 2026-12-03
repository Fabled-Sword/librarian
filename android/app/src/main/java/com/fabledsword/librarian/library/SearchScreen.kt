package com.fabledsword.librarian.library

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.fabledsword.librarian.nav.Route
import com.fabledsword.librarian.ui.count
import com.fabledsword.librarian.ui.joinNames
import com.fabledsword.librarian.ui.mediumLabel
import com.fabledsword.librarian.ui.uniqueItems

/** The web's navbar search: on your shelf, authors, narrators, series. */
@Composable
fun SearchScreen(
    go: (Route) -> Unit,
    back: () -> Unit,
    format: String,
    model: SearchViewModel = viewModel(),
) {
    val state by model.state.collectAsStateWithLifecycle()
    Column {
        TopLine(title = "Search", back = back)
        OutlinedTextField(
            value = state.query,
            onValueChange = model::type,
            label = { Text("Title, author or narrator") },
            singleLine = true,
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
            modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp),
        )
        val results = state.results ?: return@Column
        Loaded(results, { model.type(state.query) }) { found ->
            if (found.isEmpty) Empty("Nothing on your shelf matches “${state.query.trim()}”.")
            LazyColumn(contentPadding = PaddingValues(vertical = 8.dp)) {
                if (found.shelf.isNotEmpty()) item { SectionTitle("On your shelf") }
                uniqueItems(found.shelf, { "b:${it.editionId}" }) { hit ->
                    ListRow(
                        title = hit.title,
                        line =
                            listOf(
                                joinNames(hit.authors),
                                mediumLabel(hit.format),
                            ).filter { it.isNotEmpty() }.joinToString(" · "),
                        onClick = { go(Route.Book(hit.editionId)) },
                    )
                }
                if (found.authors.isNotEmpty()) item { SectionTitle("Authors") }
                uniqueItems(found.authors, { "a:${it.id}" }) { author ->
                    ListRow(author.name, "", onClick = { go(Route.Author(author.id, author.name)) })
                }
                if (found.narrators.isNotEmpty()) item { SectionTitle("Narrators") }
                uniqueItems(found.narrators, { "n:${it.id}" }) { narrator ->
                    ListRow(narrator.name, "", onClick = { go(Route.Narrator(narrator.id, narrator.name)) })
                }
                if (found.series.isNotEmpty()) item { SectionTitle("Series") }
                uniqueItems(found.series, { "s:${it.id}" }) { series ->
                    ListRow(
                        title = series.name,
                        line =
                            listOf(
                                series.authorName,
                                count(series.books, "book"),
                            ).filter { it.isNotEmpty() }.joinToString(" · "),
                        onClick = { go(Route.Series(series.id, series.name, format)) },
                    )
                }
            }
        }
    }
}

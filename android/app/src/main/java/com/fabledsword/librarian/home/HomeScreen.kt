package com.fabledsword.librarian.home

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.fabledsword.librarian.account.AccountScreen
import com.fabledsword.librarian.library.AuthorScreen
import com.fabledsword.librarian.library.BarButton
import com.fabledsword.librarian.library.BookScreen
import com.fabledsword.librarian.library.LibraryScreen
import com.fabledsword.librarian.library.LibraryViewModel
import com.fabledsword.librarian.library.NarratorScreen
import com.fabledsword.librarian.library.SearchScreen
import com.fabledsword.librarian.library.SeriesScreen
import com.fabledsword.librarian.library.ShelvesScreen
import com.fabledsword.librarian.library.Starter
import com.fabledsword.librarian.nav.Navigation
import com.fabledsword.librarian.nav.Route
import com.fabledsword.librarian.offline.DownloadsScreen
import com.fabledsword.librarian.player.MiniPlayer
import com.fabledsword.librarian.player.PlayerScreen
import com.fabledsword.librarian.player.PlayerUiState
import com.fabledsword.librarian.player.PlayerViewModel
import com.fabledsword.librarian.reader.ReaderScreen
import com.fabledsword.librarian.ui.Glyphs

/**
 * The signed-in app: whichever page is on top of the stack, with Back walking
 * it down. [session] keys what it holds, so signing in again, perhaps as
 * somebody else, starts from that reader's library rather than the last one's.
 */
@Composable
fun HomeScreen(
    session: String,
    model: HomeViewModel = viewModel(key = "home:$session"),
    navigation: Navigation = viewModel(key = "nav:$session"),
    library: LibraryViewModel = viewModel(key = "library:$session"),
    player: PlayerViewModel = viewModel(),
) {
    val stack by navigation.stack.collectAsStateWithLifecycle()
    val shelf by library.state.collectAsStateWithLifecycle()
    val playing by player.state.collectAsStateWithLifecycle(PlayerUiState())
    BackHandler(enabled = stack.size > 1) { navigation.back() }
    val go: (Route) -> Unit = navigation::go
    val back: () -> Unit = { navigation.back() }
    Surface(modifier = Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.background) {
        Column(Modifier.safeDrawingPadding()) {
            Box(Modifier.weight(1f)) {
                when (val route = stack.last()) {
                    Route.Home ->
                        ShelvesScreen(
                            go = go,
                            account = { AccountMenu(model, go) },
                            starter = shelfStarter(player, playing, go),
                            model = library,
                        )
                    // A series found by search is listed in the open library's medium.
                    Route.Search -> SearchScreen(go = go, back = back, format = shelf.open?.format ?: "audiobook")
                    Route.Player -> PlayerScreen(player, back)
                    Route.Library -> LibraryScreen(go, back, shelf.open?.id, shelfStarter(player, playing, go))
                    is Route.Book ->
                        BookScreen(route, go, back) { book ->
                            openBook(book.format, book.id, book.title, go) { player.play(book) }
                        }
                    is Route.Reader -> ReaderScreen(route, back)
                    Route.Downloads ->
                        DownloadsScreen(back, open = { kept ->
                            openBook(kept.format, kept.editionId, kept.title, go) { player.play(kept.editionId) }
                        })
                    is Route.Author -> AuthorScreen(route, go, back)
                    is Route.Narrator -> NarratorScreen(route, go, back)
                    Route.Account -> AccountScreen(model.server, back)
                    is Route.Series -> SeriesScreen(route, go, back, shelfStarter(player, playing, go))
                }
            }
            if (stack.last() != Route.Player) {
                MiniPlayer(playing, open = { go(Route.Player) }, toggle = player::toggle, skip = player::skip)
            }
        }
    }
}

/**
 * A book started from a shelf, without its page: an audiobook plays where it
 * is, as on the web, and the mini player appears; an ebook opens in the reader.
 */
private fun shelfStarter(
    player: PlayerViewModel,
    playing: PlayerUiState,
    go: (Route) -> Unit,
) = Starter(
    start = { book ->
        if (book.format == "audiobook") player.play(book.id) else go(Route.Reader(book.id, book.title))
    },
    toggle = player::toggle,
    playing = playing.book?.editionId?.takeIf { playing.playing },
)

/** An audiobook goes to the player, playing; anything else opens in the reader. */
private fun openBook(
    format: String,
    id: String,
    title: String,
    go: (Route) -> Unit,
    play: () -> Unit,
) {
    if (format == "audiobook") {
        play()
        go(Route.Player)
    } else {
        go(Route.Reader(id, title))
    }
}

/**
 * The person at the top of the library opens the account menu, as the web's
 * does: who is signed in, and where, then the account page and the way out.
 */
@Composable
private fun AccountMenu(
    model: HomeViewModel,
    go: (Route) -> Unit,
) {
    val greeting by model.greeting.collectAsStateWithLifecycle()
    var open by remember { mutableStateOf(false) }
    Box {
        BarButton(Glyphs.Person, "Your account") { open = true }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                if (greeting.isNotEmpty()) Text(greeting, style = MaterialTheme.typography.bodyMedium)
                Text(
                    model.server.substringAfter("://").trimEnd('/'),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            HorizontalDivider()
            DropdownMenuItem(text = { Text("Account") }, onClick = {
                open = false
                go(Route.Account)
            })
            DropdownMenuItem(text = { Text("Sign out") }, onClick = {
                open = false
                model.signOut()
            })
        }
    }
}

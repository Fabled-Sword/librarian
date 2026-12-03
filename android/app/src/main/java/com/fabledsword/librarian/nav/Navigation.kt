package com.fabledsword.librarian.nav

import androidx.lifecycle.ViewModel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

/** Where the reader is. Each carries what its page needs to ask for, and the title to show while it does. */
sealed interface Route {
    /** What to read next: the open library's shelves. */
    data object Home : Route

    /** Everything on the shelf, browsed by hand, a tab for each way in. */
    data object Library : Route

    data object Search : Route

    data object Player : Route

    /** Books kept on the phone. */
    data object Downloads : Route

    /** Your Hardcover link, and a scan now for an admin; the rest is the web's. */
    data object Account : Route

    data class Book(
        val id: String,
    ) : Route

    data class Author(
        val id: String,
        val name: String,
    ) : Route

    data class Narrator(
        val id: String,
        val name: String,
    ) : Route

    /** The web reader, hosted; [title] shows until the book says its own. */
    data class Reader(
        val id: String,
        val title: String,
    ) : Route

    data class Series(
        val id: String,
        val name: String,
        val format: String,
    ) : Route
}

/**
 * The way back: a stack with Home at the bottom, which Back pops. Held
 * in a ViewModel so a rotation keeps it. Hand-kept rather than
 * navigation-compose, which would be a new dependency for five pages.
 */
class Navigation : ViewModel() {
    private val mutable = MutableStateFlow<List<Route>>(listOf(Route.Home))
    val stack: StateFlow<List<Route>> = mutable.asStateFlow()

    fun go(route: Route) = mutable.update { if (it.last() == route) it else it + route }

    /** False at the bottom, where Back leaves the app. */
    fun back(): Boolean {
        val popped = mutable.value.size > 1
        if (popped) mutable.update { it.dropLast(1) }
        return popped
    }
}

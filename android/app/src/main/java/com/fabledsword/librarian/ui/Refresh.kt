package com.fabledsword.librarian.ui

import androidx.compose.foundation.layout.BoxScope
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Modifier
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.delay

/** How often a page on screen asks the server again by itself. */
const val REFRESH_EVERY_MS = 5 * 60 * 1000L

/**
 * A page the reader can pull down to ask the server again, at once. It also
 * asks again by itself: every [REFRESH_EVERY_MS] while it is on screen, and
 * as soon as the app comes back to the front.
 *
 * [refresh] must keep what the page shows until the answer is in; a refresh
 * that blanked the page to a spinner every five minutes would be worse than
 * none.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun Refreshing(
    refreshing: Boolean,
    refresh: () -> Unit,
    modifier: Modifier = Modifier,
    content: @Composable BoxScope.() -> Unit,
) {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val latest by rememberUpdatedState(refresh)
    LaunchedEffect(lifecycle) {
        var returning = false
        // Re-entered on every return to the front, and cancelled on leaving,
        // so a page in the background never asks.
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            if (returning) latest()
            returning = true
            while (true) {
                delay(REFRESH_EVERY_MS)
                latest()
            }
        }
    }
    PullToRefreshBox(isRefreshing = refreshing, onRefresh = refresh, modifier = modifier, content = content)
}

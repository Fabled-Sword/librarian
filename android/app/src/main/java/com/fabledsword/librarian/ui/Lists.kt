package com.fabledsword.librarian.ui

import androidx.compose.foundation.lazy.LazyItemScope
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.runtime.Composable

/**
 * Rows from the server, each key drawn once. Compose throws on a key a list
 * has already placed, while it measures, and that closes the app:
 * one book next in two series, a collection at two places in one series, a
 * row that moved between two pages. The data can say a thing twice; the
 * screen shows it once.
 */
fun <T> LazyListScope.uniqueItems(
    items: List<T>,
    key: (T) -> Any,
    content: @Composable LazyItemScope.(T) -> Unit,
) = items(items.distinctBy(key), key = key, itemContent = content)

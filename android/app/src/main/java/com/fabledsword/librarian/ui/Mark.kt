package com.fabledsword.librarian.ui

import androidx.compose.foundation.layout.size
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.fabledsword.librarian.R

/**
 * The app's mark: the web's (web/src/lib/Logo.svelte), traced from the
 * logo artwork, drawn in the accent. One of the places the house style
 * lets the accent appear, as it is in the web's header.
 */
@Composable
fun Mark(
    modifier: Modifier = Modifier,
    size: Dp = 40.dp,
) {
    Icon(
        painterResource(R.drawable.ic_logo),
        contentDescription = "Fabled Librarian",
        tint = MaterialTheme.colorScheme.primary,
        modifier = modifier.size(size),
    )
}

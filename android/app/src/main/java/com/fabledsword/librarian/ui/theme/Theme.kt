package com.fabledsword.librarian.ui.theme

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color

// Design system 8 (Fabled Librarian, a child of FabledSword), the same values
// as web/src/lib/tokens.css. The accent is the one token this app overrides:
// dusty brick #B76263.
private val accent = Color(0xFFB76263)
private val actionPrimary = Color(0xFF4A5D3F)
private val destructive = Color(0xFF6B2118)

private val dark =
    darkColorScheme(
        primary = accent,
        onPrimary = Color(0xFFE8E4D8),
        secondary = actionPrimary,
        background = Color(0xFF14171A),
        onBackground = Color(0xFFE8E4D8),
        surface = Color(0xFF1E2228),
        onSurface = Color(0xFFE8E4D8),
        surfaceVariant = Color(0xFF2C313A),
        onSurfaceVariant = Color(0xFFC2BFB4),
        outline = Color(0xFF3F4651),
        error = destructive,
    )

private val light =
    lightColorScheme(
        primary = accent,
        onPrimary = Color(0xFFFBF8F0),
        secondary = actionPrimary,
        background = Color(0xFFF5F1E8),
        onBackground = Color(0xFF14171A),
        surface = Color(0xFFFBF8F0),
        onSurface = Color(0xFF14171A),
        surfaceVariant = Color(0xFFEFEAE0),
        onSurfaceVariant = Color(0xFF5A5852),
        outline = Color(0xFFD9D6CE),
        error = destructive,
    )

@Composable
fun LibrarianTheme(content: @Composable () -> Unit) {
    MaterialTheme(
        colorScheme = if (isSystemInDarkTheme()) dark else light,
        content = content,
    )
}

package com.fabledsword.librarian.ui

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.layout.SubcomposeLayout
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp

// The web's settings look (web/src/lib/settings/SettingGroups.svelte): a
// title over one raised plate, its rows ruled apart. The sizes are its tokens:
// a 0.5px border, the 8px radius, rows padded 8 by 16.
private val PLATE_CORNER = 8.dp
private val RULE = 0.5.dp
private val ROW_MIN = 48.dp
private val EDGE = 16.dp
private val ROW_PAD = 8.dp
private val TITLE_GAP = 8.dp
private val SPINNER = 16.dp
private val SPINNER_STROKE = 2.dp
private const val CHEVRON_TURN = 180f

/**
 * One group of settings: its title, and its rows on one plate, a rule between
 * each two. A row left out (an `if` that is false) leaves no rule behind.
 * Hierarchy comes from what a row says, never from a plate of its own.
 */
@Composable
fun Section(
    title: String,
    modifier: Modifier = Modifier,
    content: @Composable () -> Unit,
) {
    Column(modifier.fillMaxWidth().padding(horizontal = EDGE), verticalArrangement = Arrangement.spacedBy(TITLE_GAP)) {
        Text(title, style = MaterialTheme.typography.titleMedium, modifier = Modifier.padding(top = EDGE))
        Surface(
            modifier = Modifier.fillMaxWidth(),
            shape = RoundedCornerShape(PLATE_CORNER),
            color = MaterialTheme.colorScheme.surface,
            border = BorderStroke(RULE, MaterialTheme.colorScheme.outline),
        ) { Ruled(content) }
    }
}

/** The rows stacked, with a rule along the top of every one but the first. */
@Composable
private fun Ruled(content: @Composable () -> Unit) {
    val line = MaterialTheme.colorScheme.outline
    SubcomposeLayout { constraints ->
        val loose = constraints.copy(minHeight = 0)
        val rows = subcompose(Slot.Rows, content).map { it.measure(loose) }
        val rules =
            subcompose(Slot.Rules) {
                repeat(maxOf(rows.size - 1, 0)) { HorizontalDivider(thickness = RULE, color = line) }
            }.map { it.measure(loose) }
        val width = if (constraints.hasBoundedWidth) constraints.maxWidth else rows.maxOfOrNull { it.width } ?: 0
        layout(width, rows.sumOf { it.height }) {
            var y = 0
            rows.forEachIndexed { i, row ->
                row.place(0, y)
                if (i > 0) rules[i - 1].place(0, y)
                y += row.height
            }
        }
    }
}

private enum class Slot { Rows, Rules }

/**
 * One setting, as a menu line: a title, at most one short line under it, and
 * its control or value at the end. With [onClick] the whole row is the tap
 * target. [error] draws a row that is a problem in the error colour.
 */
@Composable
fun SettingRow(
    title: String,
    modifier: Modifier = Modifier,
    summary: String? = null,
    error: Boolean = false,
    onClick: (() -> Unit)? = null,
    trailing: @Composable (RowScope.() -> Unit)? = null,
) {
    val tappable = if (onClick != null) Modifier.clickable(role = Role.Button, onClick = onClick) else Modifier
    Row(
        modifier =
            modifier
                .fillMaxWidth()
                .heightIn(min = ROW_MIN)
                .then(tappable)
                .padding(EDGE, ROW_PAD),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(EDGE),
    ) {
        Column(Modifier.weight(1f)) {
            Text(
                title,
                style = MaterialTheme.typography.bodyLarge,
                color = if (error) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurface,
            )
            if (summary != null) Muted(summary, error)
        }
        if (trailing != null) Row(verticalAlignment = Alignment.CenterVertically, content = trailing)
    }
}

/** A row's one quiet line, or any short note on a plate. */
@Composable
fun Muted(
    said: String,
    error: Boolean = false,
) {
    Text(
        said,
        style = MaterialTheme.typography.bodyMedium,
        color = if (error) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
    )
}

/** A line of a plate that is only words: what a press did, or why it did not. */
@Composable
fun Note(
    said: String,
    error: Boolean = false,
) {
    Box(Modifier.fillMaxWidth().padding(EDGE, ROW_PAD)) { Muted(said, error) }
}

/** A value at a row's end, right-aligned so a column of them reads down. */
@Composable
fun RowValue(said: String) =
    Text(said, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)

/** Something under way, at a row's end. */
@Composable
fun RowSpinner() = CircularProgressIndicator(Modifier.size(SPINNER), strokeWidth = SPINNER_STROKE)

/** The row opens somewhere else. */
@Composable
fun RowChevron() =
    Icon(
        Glyphs.Back,
        contentDescription = null,
        tint = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.rotate(CHEVRON_TURN),
    )

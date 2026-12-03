package com.fabledsword.librarian.player

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.fabledsword.librarian.api.Bookmark
import com.fabledsword.librarian.library.Empty
import com.fabledsword.librarian.ui.Cover
import com.fabledsword.librarian.ui.Glyphs
import com.fabledsword.librarian.ui.clock
import com.fabledsword.librarian.ui.speedLabel

private val COVER_MAX = 320.dp
private const val COVER_PX = 960
private val SPEEDS = listOf(0.8f, 1f, 1.2f, 1.5f, 1.75f, 2f)
private val SLEEP_MINUTES = listOf(15, 30, 45, 60)
private val TRANSPORT = 34.dp
private val PLAY = 64.dp
private const val SPEED_MATCH = 0.01f

/**
 * The player: a way down, the cover, what is playing, a row of buttons that
 * each open their own menu — speed, sleep, chapters — the output it plays on,
 * then the scrubber and the transport. Nothing is laid out flat that a press
 * can open instead.
 */
@Composable
fun PlayerScreen(
    model: PlayerViewModel,
    back: () -> Unit,
) {
    val state by model.state.collectAsStateWithLifecycle(PlayerUiState())
    val speakerVolume by model.speakerVolume.collectAsStateWithLifecycle(null)
    val book = state.book
    var choosing by remember { mutableStateOf(false) }
    Column(Modifier.fillMaxSize()) {
        Row(Modifier.fillMaxWidth().padding(4.dp)) {
            IconButton(onClick = back, modifier = Modifier.semantics { contentDescription = "Close the player" }) {
                Icon(Glyphs.Down, contentDescription = null)
            }
        }
        if (choosing) OutputSheet(state, model) { choosing = false }
        if (book == null) {
            Empty(state.problem ?: "Nothing is playing.")
            return@Column
        }
        Column(
            modifier = Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 24.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp, Alignment.CenterVertically),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Cover(
                book.coverUrl,
                COVER_PX,
                Modifier.widthIn(max = COVER_MAX).fillMaxWidth().aspectRatio(1f),
            )
            Titles(book, state)
            Actions(book, state, model)
            OutputChip(state.speaker) { choosing = true }
            speakerVolume?.let { SpeakerVolume(it, state.speaker.orEmpty(), model::setSpeakerVolume) }
            Column {
                Scrubber(state.seconds, book.timeline.total, model::seekTo)
                Transport(state, model)
            }
            Spacer(Modifier.height(8.dp))
        }
    }
}

@Composable
private fun Titles(
    book: Listening,
    state: PlayerUiState,
) {
    Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text(
            book.title,
            style = MaterialTheme.typography.headlineSmall,
            textAlign = TextAlign.Center,
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
        )
        if (book.authors.isNotEmpty()) {
            Text(
                book.authors.joinToString(", "),
                style = MaterialTheme.typography.titleMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                textAlign = TextAlign.Center,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        book.timeline.chapterAt(state.seconds)?.title?.takeIf { it.isNotBlank() }?.let {
            Text(
                it,
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                textAlign = TextAlign.Center,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        book.timeline.qualityAt(state.seconds)?.let {
            Text(
                it,
                style = MaterialTheme.typography.labelSmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                textAlign = TextAlign.Center,
                maxLines = 1,
            )
        }
        state.problem?.let { Text(it, color = MaterialTheme.colorScheme.error, textAlign = TextAlign.Center) }
    }
}

/**
 * Speed, sleep and chapters: a button each, each opening its own choices.
 * Then More, for what is seldom wanted: skip-silence, which few listeners
 * reach for, and the skip lengths, set once and left.
 */
@Composable
private fun Actions(
    book: Listening,
    state: PlayerUiState,
    model: PlayerViewModel,
) {
    var chapters by remember { mutableStateOf(false) }
    var skipping by remember { mutableStateOf(false) }
    var marking by remember { mutableStateOf(false) }
    Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
        SpeedMenu(state.speed, model::setSpeed)
        SleepMenu(state, model)
        if (book.timeline.chapters.isNotEmpty()) {
            Labelled(Glyphs.Chapters, "Chapters", "Chapters") { chapters = true }
        }
        Labelled(Glyphs.Bookmark, "Marks", "Bookmarks") {
            model.bookmarks.load()
            marking = true
        }
        Box {
            var more by remember { mutableStateOf(false) }
            Labelled(Glyphs.More, "More", "More") { more = true }
            DropdownMenu(expanded = more, onDismissRequest = { more = false }) {
                DropdownMenuItem(
                    text = { Text("Skip silence") },
                    trailingIcon = { Switch(checked = state.skipSilence, onCheckedChange = null) },
                    onClick = { model.skipSilence(!state.skipSilence) },
                )
                DropdownMenuItem(
                    text = { Text("Skip lengths") },
                    trailingIcon = {
                        Text(
                            "${state.skips.back} s · ${state.skips.forward} s",
                            style = MaterialTheme.typography.labelMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    },
                    onClick = {
                        more = false
                        skipping = true
                    },
                )
            }
        }
    }
    if (chapters) ChaptersSheet(book, state.seconds, { model.seekTo(it) }) { chapters = false }
    if (skipping) SkipSheet(state.skips, model.skipLengths::set) { skipping = false }
    if (marking) BookmarksSheet(state, model) { marking = false }
}

/**
 * A button with its glyph and a word under it saying what is set — "1.2×",
 * "23 min" — so the state reads without opening the menu.
 */
@Composable
private fun Labelled(
    glyph: ImageVector,
    caption: String,
    label: String,
    on: Boolean = false,
    onClick: () -> Unit,
) {
    val tint = if (on) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant
    TextButton(
        onClick = onClick,
        // Five side by side on a narrow phone: the default padding would push the last off.
        contentPadding = PaddingValues(horizontal = 8.dp, vertical = 8.dp),
        modifier = Modifier.semantics { contentDescription = label },
    ) {
        Column(horizontalAlignment = Alignment.CenterHorizontally) {
            Icon(glyph, contentDescription = null, tint = tint)
            Text(caption, style = MaterialTheme.typography.labelSmall, color = tint)
        }
    }
}

@Composable
private fun SpeedMenu(
    speed: Float,
    choose: (Float) -> Unit,
) {
    var open by remember { mutableStateOf(false) }
    Box {
        Labelled(Glyphs.Speed, speedLabel(speed), "Speed, ${speedLabel(speed)}") { open = true }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            for (choice in SPEEDS) {
                val current = kotlin.math.abs(speed - choice) < SPEED_MATCH
                DropdownMenuItem(
                    text = { Chosen(speedLabel(choice), current) },
                    onClick = {
                        choose(choice)
                        open = false
                    },
                )
            }
        }
    }
}

@Composable
private fun SleepMenu(
    state: PlayerUiState,
    model: PlayerViewModel,
) {
    var open by remember { mutableStateOf(false) }
    val caption = sleepCaption(state.sleep, state.sleepMinutes)
    Box {
        Labelled(Glyphs.Sleep, caption, "Sleep timer, $caption", on = state.sleep != Sleep.Off) { open = true }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            DropdownMenuItem(text = { Chosen("Off", state.sleep == Sleep.Off) }, onClick = {
                model.sleep(0)
                open = false
            })
            for (minutes in SLEEP_MINUTES) {
                DropdownMenuItem(text = { Text("In $minutes minutes") }, onClick = {
                    model.sleep(minutes)
                    open = false
                })
            }
            DropdownMenuItem(
                text = { Chosen("At the end of this chapter", state.sleep is Sleep.EndOfChapter) },
                onClick = {
                    model.sleepAtChapterEnd()
                    open = false
                },
            )
            // Said where the timer is set, or nobody would find it.
            if (state.sleep is Sleep.At) {
                DropdownMenuItem(
                    text = {
                        Text(
                            "Shake the phone to add the time again",
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    },
                    onClick = {},
                    enabled = false,
                )
            }
        }
    }
}

/** What the sleep button says under its moon: off, the minutes left, or the chapter's end. */
fun sleepCaption(
    sleep: Sleep,
    minutes: Int?,
): String =
    when (sleep) {
        Sleep.Off -> "Sleep"
        is Sleep.At -> "${minutes ?: 0} min"
        is Sleep.EndOfChapter -> "Chapter end"
    }

/** A menu entry, bold when it is the one set. */
@Composable
private fun Chosen(
    text: String,
    current: Boolean,
) {
    Text(text, fontWeight = if (current) FontWeight.Bold else null)
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ChaptersSheet(
    book: Listening,
    seconds: Double,
    seek: (Double) -> Unit,
    dismiss: () -> Unit,
) {
    val current = book.timeline.chapterAt(seconds)
    ModalBottomSheet(onDismissRequest = dismiss) {
        Text(
            "Chapters",
            style = MaterialTheme.typography.titleMedium,
            modifier = Modifier.padding(horizontal = 24.dp, vertical = 8.dp),
        )
        LazyColumn {
            itemsIndexed(book.timeline.chapters, key = { i, c -> "$i:${c.startSeconds}" }) { _, chapter ->
                val here = chapter == current
                Row(
                    modifier =
                        Modifier
                            .fillMaxWidth()
                            .clickable {
                                seek(chapter.startSeconds)
                                dismiss()
                            }.padding(horizontal = 24.dp, vertical = 12.dp),
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Text(
                        chapter.title.ifBlank { "Chapter ${chapter.ordinal + 1}" },
                        style = MaterialTheme.typography.bodyLarge,
                        fontWeight = if (here) FontWeight.Bold else null,
                        color = if (here) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.weight(1f),
                    )
                    Text(
                        clock(chapter.startSeconds),
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
        }
    }
}

/** The chapter before, back and on by the chosen lengths either side of play, the next chapter. */
@Composable
private fun Transport(
    state: PlayerUiState,
    model: PlayerViewModel,
) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.SpaceEvenly,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Press(Glyphs.Previous, "Previous chapter", TRANSPORT, onClick = model::previousChapter)
        Press(Glyphs.Rewind, "Back ${state.skips.back} seconds", TRANSPORT) {
            model.skip(-state.skips.back.toDouble())
        }
        Press(
            if (state.playing) Glyphs.Pause else Glyphs.Play,
            if (state.playing) "Pause" else "Play",
            PLAY,
            tint = MaterialTheme.colorScheme.primary,
            onClick = model::toggle,
        )
        Press(Glyphs.Forward, "On ${state.skips.forward} seconds", TRANSPORT) {
            model.skip(state.skips.forward.toDouble())
        }
        Press(Glyphs.Next, "Next chapter", TRANSPORT, onClick = model::nextChapter)
    }
}

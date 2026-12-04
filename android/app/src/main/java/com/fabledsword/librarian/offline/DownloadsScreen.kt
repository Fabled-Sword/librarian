package com.fabledsword.librarian.offline

import android.Manifest
import android.content.pm.PackageManager
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.fabledsword.librarian.api.BookDetail
import com.fabledsword.librarian.library.Empty
import com.fabledsword.librarian.library.ListRow
import com.fabledsword.librarian.library.SectionTitle
import com.fabledsword.librarian.library.TopLine
import com.fabledsword.librarian.ui.RowValue
import com.fabledsword.librarian.ui.Section
import com.fabledsword.librarian.ui.SettingRow
import com.fabledsword.librarian.ui.joinNames
import com.fabledsword.librarian.ui.uniqueItems
import kotlinx.coroutines.launch

/**
 * Books kept on the phone, what they take, and how much they may: tap one to
 * play or read it, server or no server.
 */
@Composable
fun DownloadsScreen(
    back: () -> Unit,
    open: (KeptBook) -> Unit,
    model: KeepViewModel = viewModel(),
) {
    val books by model.books.collectAsStateWithLifecycle()
    val states by model.states.collectAsStateWithLifecycle()
    val cap by model.capGb.collectAsStateWithLifecycle()
    val mode by model.keepMode.collectAsStateWithLifecycle()
    Column {
        TopLine(title = "Downloads", back = back)
        LazyColumn(contentPadding = PaddingValues(bottom = 24.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            item {
                Section("On this phone") {
                    Space(model.usedBytes(), cap, model::setCap)
                    KeepWhatImOn(mode, model::setKeepMode)
                }
            }
            item { SectionTitle("Kept") }
            if (books.isEmpty()) {
                item { Empty("Nothing kept yet. A book you play or open is kept here while you're on it.") }
            }
            uniqueItems(books, { it.editionId }) { book ->
                val state = states[book.editionId]
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        ListRow(
                            title = book.title,
                            line = keptLine(book, state),
                            onClick = { open(book) }.takeIf { state == Keeping.Ready },
                        )
                    }
                    if (book.auto) TextButton(onClick = { model.claim(book.editionId) }) { Text("Keep") }
                    TextButton(onClick = { model.forget(book.editionId) }) { Text("Remove") }
                }
            }
        }
    }
}

/**
 * When a book is kept without asking. Playing or opening one keeps it on any
 * network unless this is Off; the mode decides what is fetched ahead, the
 * next book of a series.
 */
@Composable
private fun KeepWhatImOn(
    mode: KeepMode,
    choose: (KeepMode) -> Unit,
) {
    Column {
        SettingRow("Keep what I'm on", summary = keepWords(mode))
        Choices(KeepMode.entries, mode, { it.label }, choose)
    }
}

/** What a keep mode does, as its row says it. */
private fun keepWords(mode: KeepMode): String =
    when (mode) {
        KeepMode.Off -> "Only books you download"
        KeepMode.WifiOnly -> "What you play or open; the next in its series on Wi-Fi"
        KeepMode.Always -> "What you play or open, and the next in its series"
    }

/**
 * How much downloads may take. When a book needs more, books kept while the
 * reader was on them go first, then finished ones, then the ones opened
 * longest ago; a download of the reader's own asks before it pushes anything out.
 */
@Composable
private fun Space(
    used: Long,
    capGb: Int,
    choose: (Int) -> Unit,
) {
    Column {
        SettingRow(
            "Space for downloads",
            summary = "Books kept while you're on them go first",
            trailing = { RowValue("${sizeWords(used)} of $capGb GB") },
        )
        Choices(OfflinePrefs.CAPS_GB, capGb, { "$it GB" }, choose)
    }
}

/** A row's choices, under it, as chips: the one in use is selected. */
@Composable
private fun <T> Choices(
    choices: List<T>,
    chosen: T,
    label: (T) -> String,
    choose: (T) -> Unit,
) {
    LazyRow(
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, bottom = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        items(choices) { choice ->
            FilterChip(selected = choice == chosen, onClick = { choose(choice) }, label = { Text(label(choice)) })
        }
    }
}

/** "Edgar Rice Burroughs · 820 MB", or how far along it is. */
fun keptLine(
    book: KeptBook,
    state: Keeping?,
): String {
    val said =
        when (state) {
            is Keeping.Downloading -> "Downloading ${(state.fraction * PERCENT).toInt()}%"
            Keeping.Failed -> "Download failed"
            Keeping.Ready, null ->
                if (book.auto) {
                    "Kept while you're on it · ${sizeWords(
                        book.bytes,
                    )}"
                } else {
                    sizeWords(book.bytes)
                }
        }
    return listOf(joinNames(book.authors), said).filter { it.isNotEmpty() }.joinToString(" · ")
}

/** The book page's Download: what is kept of this book, and the way to keep or let it go. */
@Composable
fun KeepButton(
    book: BookDetail,
    model: KeepViewModel = viewModel(),
) {
    val states by model.states.collectAsStateWithLifecycle()
    val books by model.books.collectAsStateWithLifecycle()
    val problem by model.problem.collectAsStateWithLifecycle()
    val question by model.question.collectAsStateWithLifecycle()
    val context = LocalContext.current
    // Downloads show their progress in a notification, which Android 13 asks about first.
    val ask = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { model.keep(book) }
    val keep = {
        val asking =
            Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
                ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) !=
                PackageManager.PERMISSION_GRANTED
        if (asking) ask.launch(Manifest.permission.POST_NOTIFICATIONS) else model.keep(book)
    }
    val kept = books.firstOrNull { it.editionId == book.id }
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            if (kept == null) {
                OutlinedButton(onClick = keep) { Text("Download") }
            } else {
                Kept(kept, states[book.id], keep)
                if (kept.auto) TextButton(onClick = { model.claim(book.id) }) { Text("Keep") }
                TextButton(onClick = { model.forget(book.id) }) { Text("Remove") }
            }
        }
        problem?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium) }
    }
    question?.let { MakeRoom(it, model) }
}

/**
 * A download that would push books off the phone asks first, offering to
 * approve, make room or cancel: what would go, and the room that would spare them.
 */
@Composable
private fun MakeRoom(
    asked: RoomQuestion,
    model: KeepViewModel,
) {
    val raise = asked.raiseToGb
    AlertDialog(
        onDismissRequest = model::cancel,
        title = { Text("Make room for this book?") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (asked.going.isEmpty()) {
                    Text("It needs more than the space set aside for downloads.")
                } else {
                    Text("Downloading it would remove these from the phone:")
                    for (book in asked.going) Text("· ${book.title} (${sizeWords(book.bytes)})")
                }
                raise?.let { Text("Or allow $it GB for downloads and keep them all.") }
            }
        },
        confirmButton = {
            if (asked.going.isNotEmpty()) {
                TextButton(onClick = model::makeRoom) { Text("Remove and download") }
            } else if (raise != null) {
                TextButton(onClick = model::allowMore) { Text("Allow $raise GB") }
            }
        },
        dismissButton = {
            Row {
                if (asked.going.isNotEmpty() && raise != null) {
                    TextButton(onClick = model::allowMore) { Text("Allow $raise GB") }
                }
                TextButton(onClick = model::cancel) { Text("Cancel") }
            }
        },
    )
}

@Composable
private fun Kept(
    book: KeptBook,
    state: Keeping?,
    retry: () -> Unit,
) {
    when (state) {
        Keeping.Failed -> OutlinedButton(onClick = retry) { Text("Download failed · Try again") }
        Keeping.Ready ->
            Text(
                if (book.auto) keptLine(book, state) else "On this phone · ${sizeWords(book.bytes)}",
                style = MaterialTheme.typography.bodyMedium,
            )
        is Keeping.Downloading, null -> Text(keptLine(book, state), style = MaterialTheme.typography.bodyMedium)
    }
}

private const val PERCENT = 100

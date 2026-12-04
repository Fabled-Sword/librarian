package com.fabledsword.librarian.account

import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.fabledsword.librarian.api.DeviceGrant
import com.fabledsword.librarian.api.HardcoverAccount
import com.fabledsword.librarian.library.TopLine
import com.fabledsword.librarian.ui.Note
import com.fabledsword.librarian.ui.Refreshing
import com.fabledsword.librarian.ui.RowChevron
import com.fabledsword.librarian.ui.RowSpinner
import com.fabledsword.librarian.ui.Section
import com.fabledsword.librarian.ui.SettingRow
import com.fabledsword.librarian.update.AppVersion
import com.fabledsword.librarian.update.UpdateViewModel

/**
 * What a reader does about their account on the phone: their Hardcover link,
 * and for an admin a scan of each library now. Everything else (settings,
 * libraries, users) is the web's, one press away.
 */
@Composable
fun AccountScreen(
    server: String,
    back: () -> Unit,
    running: RunningViewModel = viewModel(),
    hardcover: HardcoverViewModel = viewModel(),
    updates: UpdateViewModel = viewModel(),
) {
    val link by hardcover.state.collectAsStateWithLifecycle()
    val run by running.state.collectAsStateWithLifecycle()
    val refreshing by running.refreshing.collectAsStateWithLifecycle()
    Column {
        TopLine(title = "Account", back = back)
        Refreshing(refreshing, {
            updates.check()
            running.reload()
            hardcover.reload()
        }) {
            LazyColumn(contentPadding = PaddingValues(bottom = 24.dp)) {
                // First, as on the web's Account: this app, and whether a newer one waits.
                item { AppVersion(updates) }
                item { Section("Hardcover") { Hardcover(link, hardcover) } }
                if (run.admin) {
                    item { Section("Running the library") { Running(run, running) } }
                }
                item {
                    Section("Everything else") {
                        if (!run.admin && run.said.isNotEmpty()) Note(run.said, error = true)
                        OnTheWeb(server)
                    }
                }
            }
        }
    }
}

/** The reader's Hardcover link, as rows: how it stands, and what can be done about it. */
@Composable
private fun Hardcover(
    link: LinkState,
    model: HardcoverViewModel,
) {
    val account = link.account
    val pending = link.pending
    when {
        link.loadError.isNotEmpty() -> SettingRow("Hardcover", summary = link.loadError, error = true)
        account == null -> SettingRow("Hardcover", summary = "Reading your link…", trailing = { RowSpinner() })
        pending != null -> Linking(pending, model)
        else -> Linked(account, link, model)
    }
    if (link.note.isNotEmpty()) Note(link.note)
    if (link.error.isNotEmpty()) Note(link.error, error = true)
}

/** A sign-in by code under way: the code, where to enter it, and a way out. */
@Composable
private fun Linking(
    pending: DeviceGrant,
    model: HardcoverViewModel,
) {
    val open = LocalUriHandler.current
    SettingRow(
        "Code to enter at Hardcover",
        summary = "Waiting for you to enter it…",
        trailing = {
            Text(pending.userCode, style = MaterialTheme.typography.titleLarge, fontFamily = FontFamily.Monospace)
        },
    )
    SettingRow(
        "Open Hardcover",
        onClick = { open.openUri(pending.verificationUriComplete.ifEmpty { pending.verificationUri }) },
        trailing = { RowChevron() },
    )
    SettingRow("Cancel", onClick = model::cancel)
}

/** How the link stands, and, once linked, what is sent and the reader's goals. */
@Composable
private fun Linked(
    account: HardcoverAccount,
    link: LinkState,
    model: HardcoverViewModel,
) {
    SettingRow(
        "Hardcover",
        summary = linkedLine(account),
        error = account.state == "relink",
        trailing = {
            when {
                account.linked -> TextButton(onClick = model::unlink, enabled = !link.busy) { Text("Unlink") }
                account.oauthAvailable -> Button(onClick = model::connect, enabled = !link.busy) { Text("Link") }
            }
        },
    )
    if (!account.linked) {
        if (!account.oauthAvailable) Note("This server cannot link by code; link with a token on the web.")
        return
    }
    SettingRow(
        "Send my reading",
        summary = "What I start, finish and give up on",
        onClick = { model.setSending(!account.sendStatus) }.takeIf { !link.busy },
        trailing = {
            Switch(checked = account.sendStatus, onCheckedChange = model::setSending, enabled = !link.busy)
        },
    )
    for (goal in link.goals) SettingRow(goal.description.ifEmpty { "Reading goal" }, summary = goalLine(goal))
    if (link.goalsNote.isNotEmpty()) Note(link.goalsNote)
}

/** For an admin: a scan of each library now. */
@Composable
private fun Running(
    running: RunningUiState,
    model: RunningViewModel,
) {
    for (library in running.libraries) {
        SettingRow(
            library.name,
            trailing = {
                if (library.id in running.busy) {
                    RowSpinner()
                } else {
                    TextButton(onClick = { model.scan(library) }) { Text("Scan now") }
                }
            },
        )
    }
    if (running.said.isNotEmpty()) Note(running.said)
}

/** Settings, libraries and people are the web's: this opens it. */
@Composable
private fun OnTheWeb(server: String) {
    val context = LocalContext.current
    SettingRow(
        "Open the web app",
        summary = "Reading settings, Hardcover sending and the library",
        onClick = {
            try {
                context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse("${server.trimEnd('/')}/account")))
            } catch (ignored: ActivityNotFoundException) {
                // No browser on the phone: nothing to open it in.
            }
        },
        trailing = { RowChevron() },
    )
}

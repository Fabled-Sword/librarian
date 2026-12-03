package com.fabledsword.librarian.account

import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.fabledsword.librarian.library.SectionTitle
import com.fabledsword.librarian.library.TopLine
import com.fabledsword.librarian.ui.Refreshing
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
            LazyColumn(
                contentPadding = PaddingValues(bottom = 24.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                // First, as on the web's Account: this app, and whether a newer one waits.
                item { Box(Modifier.padding(horizontal = 16.dp)) { AppVersion(updates) } }
                item { SectionTitle("Hardcover") }
                item { Hardcover(link, hardcover) }
                if (run.admin) {
                    item { SectionTitle("Running the library") }
                    item { Running(run, running) }
                } else if (run.said.isNotEmpty()) {
                    item { Box(Modifier.padding(horizontal = 16.dp)) { Said(run.said, error = true) } }
                }
                item { SectionTitle("Everything else") }
                item { OnTheWeb(server) }
            }
        }
    }
}

@Composable
private fun Hardcover(
    link: LinkState,
    model: HardcoverViewModel,
) {
    val open = LocalUriHandler.current
    Column(Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        val account = link.account
        val pending = link.pending
        when {
            link.loadError.isNotEmpty() -> Said(link.loadError, error = true)
            account == null -> Said("Reading your Hardcover link…")
            pending != null -> {
                Said("Enter this code at Hardcover to link your account:")
                Text(
                    pending.userCode,
                    style = MaterialTheme.typography.headlineMedium,
                    fontFamily = FontFamily.Monospace,
                )
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Button(
                        onClick = { open.openUri(pending.verificationUriComplete.ifEmpty { pending.verificationUri }) },
                    ) {
                        Text("Open Hardcover")
                    }
                    TextButton(onClick = model::cancel) { Text("Cancel") }
                }
                Said("Waiting for you to enter it…")
            }
            else -> {
                Said(linkedLine(account))
                if (account.linked) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            "Send what I start, finish and give up on to my Hardcover",
                            style = MaterialTheme.typography.bodyMedium,
                            modifier = Modifier.weight(1f),
                        )
                        Switch(checked = account.sendStatus, onCheckedChange = model::setSending, enabled = !link.busy)
                    }
                    for (goal in link.goals) {
                        Text(goal.description.ifEmpty { "Reading goal" }, style = MaterialTheme.typography.bodyLarge)
                        Said(goalLine(goal))
                    }
                    if (link.goalsNote.isNotEmpty()) Said(link.goalsNote)
                    OutlinedButton(onClick = model::unlink, enabled = !link.busy) { Text("Unlink") }
                } else if (account.oauthAvailable) {
                    Button(onClick = model::connect, enabled = !link.busy) { Text("Link with a code") }
                } else {
                    Said("This server cannot link by code; link with a token on the web.")
                }
            }
        }
        if (link.note.isNotEmpty()) Said(link.note)
        if (link.error.isNotEmpty()) Said(link.error, error = true)
    }
}

/** For an admin: a scan of each library now. */
@Composable
private fun Running(
    running: RunningUiState,
    model: RunningViewModel,
) {
    Column(Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        for (library in running.libraries) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(library.name, style = MaterialTheme.typography.bodyLarge, modifier = Modifier.weight(1f))
                TextButton(onClick = { model.scan(library) }, enabled = library.id !in running.busy) {
                    Text("Scan now")
                }
            }
        }
        if (running.said.isNotEmpty()) Said(running.said)
    }
}

/** Settings, libraries and people are the web's: this opens it. */
@Composable
private fun OnTheWeb(server: String) {
    val context = LocalContext.current
    Column(Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Said("Your reading settings, what is sent to Hardcover, and running the library are on the web.")
        OutlinedButton(
            onClick = {
                try {
                    context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse("${server.trimEnd('/')}/account")))
                } catch (ignored: ActivityNotFoundException) {
                    // No browser on the phone: nothing to open it in.
                }
            },
        ) { Text("Open the web app") }
    }
}

@Composable
private fun Said(
    text: String,
    error: Boolean = false,
) {
    Text(
        text,
        style = MaterialTheme.typography.bodyMedium,
        color = if (error) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
    )
}

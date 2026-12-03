package com.fabledsword.librarian.signin

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.fabledsword.librarian.ui.Mark

/**
 * Where the reader's Librarian is, then who they are on it. [notice] says why
 * they are here, when the app signed them out rather than they themselves.
 */
@Composable
fun SignInScreen(
    notice: String?,
    model: SignInViewModel = viewModel(),
) {
    val state by model.state.collectAsStateWithLifecycle()
    Surface(modifier = Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.background) {
        Column(
            modifier = Modifier.safeDrawingPadding().verticalScroll(rememberScrollState()).padding(24.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Mark(size = 56.dp)
                Text("Fabled Librarian", style = MaterialTheme.typography.headlineMedium)
            }
            if (notice != null && state.problem == null) {
                Text(notice, style = MaterialTheme.typography.bodyMedium)
            }
            val server = state.server
            if (server == null) {
                AddressStep(state, model)
            } else {
                AccountStep(state, server, model)
            }
            state.problem?.let {
                Text(it, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.error)
            }
        }
    }
}

@Composable
private fun AddressStep(
    state: SignInUiState,
    model: SignInViewModel,
) {
    OutlinedTextField(
        value = state.address,
        onValueChange = model::address,
        label = { Text("Your server's address") },
        placeholder = { Text("books.example.com") },
        singleLine = true,
        enabled = !state.busy,
        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Go),
        keyboardActions = KeyboardActions(onGo = { model.connect() }),
        modifier = Modifier.fillMaxWidth(),
    )
    if (state.address.isNotBlank()) {
        Hint(addressHint(parseServerAddress(state.address)))
    }
    Button(onClick = model::connect, enabled = !state.busy && state.address.isNotBlank()) {
        Text(if (state.busy) "Connecting…" else "Connect")
    }
}

@Composable
private fun AccountStep(
    state: SignInUiState,
    server: Found.Server,
    model: SignInViewModel,
) {
    Hint("Fabled Librarian ${server.version} at ${server.base}")
    TextButton(onClick = model::changeServer, enabled = !state.busy) { Text("Change server") }
    OutlinedTextField(
        value = state.username,
        onValueChange = model::username,
        label = { Text("Username") },
        singleLine = true,
        enabled = !state.busy,
        keyboardOptions = KeyboardOptions(imeAction = ImeAction.Next),
        modifier = Modifier.fillMaxWidth(),
    )
    OutlinedTextField(
        value = state.password,
        onValueChange = model::password,
        label = { Text("Password") },
        singleLine = true,
        enabled = !state.busy,
        visualTransformation = PasswordVisualTransformation(),
        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, imeAction = ImeAction.Done),
        keyboardActions = KeyboardActions(onDone = { model.signIn() }),
        modifier = Modifier.fillMaxWidth(),
    )
    Button(
        onClick = model::signIn,
        enabled = !state.busy && state.username.isNotBlank() && state.password.isNotEmpty(),
    ) {
        Text(if (state.busy) "Signing in…" else "Sign in")
    }
}

@Composable
private fun Hint(text: String) {
    Text(text, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
}

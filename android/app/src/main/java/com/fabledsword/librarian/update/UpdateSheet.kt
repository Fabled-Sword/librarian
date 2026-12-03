package com.fabledsword.librarian.update

import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.SnackbarResult
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

/**
 * A newer app, told where the reader is: a snackbar at the foot of the page, never a dialog, and
 * its Update opens a sheet holding the very card Account shows, so there is
 * one place the app installs from. Each build is told at most once a day.
 * The sheet stays open through a trip to allow installs, which is where the
 * card carries on from.
 */
@Composable
fun BoxScope.UpdateNotices(model: UpdateViewModel) {
    val notices = remember { SnackbarHostState() }
    var updating by rememberSaveable { mutableStateOf(false) }
    LaunchedEffect(model) {
        model.tellHere()
        model.news.collect { news ->
            val tapped =
                notices.showSnackbar(
                    message = toldWords(news),
                    actionLabel = toldAction(news),
                    withDismissAction = true,
                    duration = SnackbarDuration.Long,
                )
            if (tapped == SnackbarResult.ActionPerformed) updating = true
        }
    }
    SnackbarHost(notices, Modifier.align(Alignment.BottomCenter).padding(12.dp))
    if (updating) UpdateSheet(model) { updating = false }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun UpdateSheet(
    model: UpdateViewModel,
    dismiss: () -> Unit,
) {
    ModalBottomSheet(onDismissRequest = dismiss) {
        AppVersion(
            model,
            Modifier.fillMaxWidth().navigationBarsPadding().padding(start = 16.dp, end = 16.dp, bottom = 16.dp),
        )
    }
}

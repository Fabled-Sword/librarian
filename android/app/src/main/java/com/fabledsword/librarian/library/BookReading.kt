package com.fabledsword.librarian.library

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.fabledsword.librarian.api.BookDetail
import com.fabledsword.librarian.offline.KeepButton

/**
 * Whether you have read it, gave up on it, and what you thought of it — the
 * web book page's row. Offered for either medium: having read a book is a fact
 * about you, whatever you read it in.
 */
@Composable
fun Reading(
    book: BookDetail,
    model: BookViewModel,
    play: (BookDetail) -> Unit,
) {
    val saving by model.saving.collectAsStateWithLifecycle()
    val problem by model.problem.collectAsStateWithLifecycle()
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        // Played in the player, or read in the reader, by its medium.
        Button(onClick = { play(book) }) { Text(if (book.format == "audiobook") "Play" else "Read") }
        KeepButton(book)
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            if (book.finished) {
                OutlinedButton(onClick = { model.markRead(false) }, enabled = !saving) { Text("Mark unread") }
            } else {
                Button(onClick = { model.markRead(true) }, enabled = !saving) { Text("Mark read") }
                OutlinedButton(onClick = { model.giveUp(!book.didNotFinish) }, enabled = !saving) {
                    Text(if (book.didNotFinish) "Back to reading" else "Did not finish")
                }
            }
        }
        val said =
            when {
                book.finished -> readLine(book)
                book.didNotFinish -> "You didn't finish this one."
                else -> ""
            }
        if (said.isNotEmpty()) Quiet(said)
        // Absent for a reader the server will not take a rating from.
        book.myRating?.let { Stars(it.rating, enabled = !saving, rate = model::rate) }
        problem?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium) }
    }
}

@Composable
private fun Quiet(text: String) {
    Text(text, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
}

/**
 * Five stars: a tap gives that many, a second tap on the same star half a
 * star less. Kept on the book, and sent to your Hardcover when you send your
 * reading there. Writing a review is the web's.
 */
@Composable
private fun Stars(
    rating: Double,
    enabled: Boolean,
    rate: (Double?) -> Unit,
) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        for (star in 1..STARS) {
            // A half star is a paler whole one rather than a half glyph, which
            // not every phone's font draws; the words beside it say "½".
            val shade =
                when {
                    rating >= star -> 1f
                    rating >= star - HALF_STAR -> HALF_SHADE
                    else -> 0f
                }
            Text(
                if (shade > 0f) "★" else "☆",
                style = MaterialTheme.typography.headlineSmall,
                color = MaterialTheme.colorScheme.primary.copy(alpha = if (shade > 0f) shade else 1f),
                modifier =
                    Modifier
                        .semantics { contentDescription = "Rate ${starWords(star.toDouble())}" }
                        .clickable(enabled = enabled) { rate(tapped(rating, star)) }
                        .padding(horizontal = 4.dp, vertical = 2.dp),
            )
        }
        if (rating > 0) {
            Quiet(starWords(rating))
            TextButton(onClick = { rate(null) }, enabled = enabled) { Text("Clear") }
        } else {
            Quiet("Not rated")
        }
    }
}

private const val STARS = 5
private const val HALF_STAR = 0.5
private const val HALF_SHADE = 0.45f

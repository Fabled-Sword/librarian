package com.fabledsword.librarian.player

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import javax.inject.Inject
import javax.inject.Singleton

/** The book in the player, with its timeline: what the service saves against and the screens draw. */
data class Listening(
    val editionId: String,
    val title: String,
    val authors: List<String>,
    val coverUrl: String?,
    val timeline: Timeline,
)

/**
 * Shared by the player's screens and its service, which run in one process:
 * the service keeps saving the position after every screen has gone.
 */
@Singleton
class NowPlaying
    @Inject
    constructor() {
        private val mutable = MutableStateFlow<Listening?>(null)
        val book: StateFlow<Listening?> = mutable.asStateFlow()

        fun start(listening: Listening) {
            mutable.value = listening
        }

        fun clear() {
            mutable.value = null
        }
    }

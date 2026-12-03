package com.fabledsword.librarian.update

import org.junit.jupiter.api.Test
import kotlin.test.assertEquals

class VersionWordsTest {
    @Test
    fun `Account says whether this app is the newest, or why it could not tell`() {
        assertEquals("Checking for a newer version…", versionWords(UpdateUiState()))
        assertEquals("This is the newest version.", versionWords(UpdateUiState(checking = false)))
        assertEquals(
            "Could not check for a newer version: Could not reach the server.",
            versionWords(UpdateUiState(checking = false, unchecked = "Could not reach the server.")),
        )
    }

    @Test
    fun `a debug build says where it updates from, since the server's app cannot install over it`() {
        assertEquals("A debug build installs from Android Studio.", versionWords(UpdateUiState(), selfUpdates = false))
    }
}

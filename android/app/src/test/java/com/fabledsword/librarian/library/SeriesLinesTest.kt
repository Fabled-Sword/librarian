package com.fabledsword.librarian.library

import com.fabledsword.librarian.api.SeriesCopy
import com.fabledsword.librarian.api.SeriesDetail
import com.fabledsword.librarian.api.SeriesVolume
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class SeriesLinesTest {
    private fun copy(
        id: String,
        format: String,
        state: String = "unread",
        holds: Int = 1,
        progress: Double? = null,
    ) = SeriesCopy(id = id, title = id, format = format, state = state, holdsWorks = holds, progress = progress)

    private fun place(
        position: String,
        vararg copies: SeriesCopy,
        finished: Boolean = false,
    ) = SeriesVolume(
        position = position,
        workId = "w$position",
        title = "Title $position",
        copies = copies.toList(),
        finished = finished,
    )

    @Test
    fun `a place opens on the copy being read, else the medium the reader came from, else one finished`() {
        val audio = copy("a", "audiobook")
        val ebook = copy("e", "ebook", state = "finished")
        val reading = copy("r", "ebook", state = "in_progress")
        assertEquals("r", leadCopy(place("1", audio, ebook, reading), "audiobook")?.id)
        assertEquals("a", leadCopy(place("1", audio, ebook), "audiobook")?.id)
        assertEquals("e", leadCopy(place("1", audio, ebook), "ebook")?.id)
        assertEquals("e", leadCopy(place("1", copy("x", "audiobook"), ebook), "")?.id)
        assertNull(leadCopy(place("1"), "ebook"))
    }

    @Test
    fun `a place says its number, its copies, and where the reader is`() {
        assertEquals("0.5. Title 0.5", volumeTitle(place("0.5")))
        assertEquals("Title ", volumeTitle(place("")))
        val omnibus = copy("o", "ebook", holds = 2, state = "in_progress", progress = 39.6)
        val v = place("2", copy("a", "audiobook"), omnibus)
        assertEquals("Audiobook · Ebook, omnibus of 2 · 40% through", volumeLine(v, omnibus))
        assertEquals("Audiobook · Finished", volumeLine(place("1", copy("a", "audiobook"), finished = true), null))
    }

    @Test
    fun `the series' action starts it, carries on, or goes on to the next`() {
        val first = place("1", copy("a", "audiobook"))
        val done = place("1", copy("a", "audiobook", state = "finished"), finished = true)
        val reading = place("2", copy("b", "audiobook", state = "in_progress"))
        val series = SeriesDetail(id = "s", name = "S")
        assertEquals("Start", seriesVerb(series.copy(volumes = listOf(first), next = first)))
        assertEquals("Next", seriesVerb(series.copy(volumes = listOf(done, first), next = first)))
        assertEquals("Continue", seriesVerb(series.copy(volumes = listOf(done, reading), next = reading)))
        assertEquals("", seriesVerb(series.copy(volumes = listOf(done))))
    }

    @Test
    fun `the series says how many books the reader has, and how many it has that they do not`() {
        val series = SeriesDetail(id = "s", name = "S", books = 3)
        assertEquals("3 books", seriesCount(series))
        assertEquals("3 books · 2 not in your library", seriesCount(series.copy(gaps = 2)))
    }
}

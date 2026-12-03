package com.fabledsword.librarian.player

import com.fabledsword.librarian.api.Chapter
import com.fabledsword.librarian.api.Track
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class TimelineTest {
    private fun track(
        id: String,
        start: Double,
        length: Double,
    ) = Track(id = id, streamUrl = "/api/media/$id/stream", startSeconds = start, durationSeconds = length)

    // A chapter-split rip: three files, and chapters that cross them.
    private val split =
        Timeline(
            tracks = listOf(track("a", 0.0, 600.0), track("b", 600.0, 600.0), track("c", 1200.0, 300.0)),
            chapters =
                listOf(
                    Chapter(0, "One", 0.0, 500.0),
                    Chapter(1, "Two", 500.0, 1300.0),
                    Chapter(2, "Three", 1300.0, 1500.0),
                ),
        )

    @Test
    fun `a point in the book is a track and an offset, and back again`() {
        assertEquals(1500.0, split.total)
        assertEquals(Place(0, 0.0), split.placeOf(0.0))
        assertEquals(Place(1, 150.0), split.placeOf(750.0))
        assertEquals(Place(2, 0.0), split.placeOf(1200.0))
        assertEquals(Place(2, 300.0), split.placeOf(9_999.0))
        assertEquals(Place(0, 0.0), split.placeOf(-5.0))
        assertEquals(750.0, split.secondsOf(1, 150.0))
    }

    @Test
    fun `the quality shown is the playing track's, and what the scan did not read is left out`() {
        val mixed =
            Timeline(
                tracks =
                    listOf(
                        track("a", 0.0, 600.0).copy(codec = "mp3", bitrateKbps = 64),
                        track("b", 600.0, 600.0).copy(codec = "mp3", bitrateKbps = 128),
                        track("c", 1200.0, 300.0).copy(codec = "flac"),
                        track("d", 1500.0, 300.0),
                    ),
                chapters = emptyList(),
            )
        assertEquals("MP3 · 64 kbps", mixed.qualityAt(10.0))
        assertEquals("MP3 · 128 kbps", mixed.qualityAt(750.0))
        assertEquals("FLAC", mixed.qualityAt(1250.0))
        assertNull(mixed.qualityAt(1600.0))
        assertNull(Timeline(emptyList(), emptyList()).qualityAt(0.0))
    }

    @Test
    fun `the chapter is the last one begun, and progress is a percentage`() {
        assertEquals("Two", split.chapterAt(750.0)?.title)
        assertEquals("Two", split.chapterAt(500.0)?.title)
        assertEquals(50.0, split.percentAt(750.0))
        assertNull(Timeline(emptyList(), emptyList()).chapterAt(10.0))
        assertEquals(0.0, Timeline(emptyList(), emptyList()).percentAt(10.0))
    }

    @Test
    fun `previous goes to this chapter's start, or the one before within its first seconds`() {
        assertEquals(500.0, split.previousChapter(750.0))
        assertEquals(0.0, split.previousChapter(502.0))
        assertEquals(0.0, split.previousChapter(1.0))
        assertEquals(1300.0, split.nextChapter(750.0))
        assertEquals(1500.0, split.nextChapter(1400.0))
    }

    @Test
    fun `with no chapters the presses move a minute`() {
        val single = Timeline(listOf(track("a", 0.0, 3600.0)), emptyList())
        assertEquals(940.0, single.previousChapter(1000.0))
        assertEquals(1060.0, single.nextChapter(1000.0))
        assertEquals(0.0, single.previousChapter(30.0))
        assertEquals(3600.0, single.nextChapter(3590.0))
    }

    @Test
    fun `a book resumes a few seconds before where it was left`() {
        assertEquals(87.696, resumeAt(92.696), 1e-9)
        assertEquals(0.0, resumeAt(3.0))
    }
}

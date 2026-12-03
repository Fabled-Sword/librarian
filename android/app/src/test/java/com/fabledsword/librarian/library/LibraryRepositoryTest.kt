package com.fabledsword.librarian.library

import com.fabledsword.librarian.api.CatalogueApi
import com.fabledsword.librarian.api.LibraryApi
import com.fabledsword.librarian.api.ReadingApi
import com.fabledsword.librarian.api.httpClient
import com.fabledsword.librarian.api.retrofit
import com.fabledsword.librarian.testing.base
import com.fabledsword.librarian.testing.envelope
import com.fabledsword.librarian.testing.json
import com.fabledsword.librarian.testing.testSession
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertTrue

class LibraryRepositoryTest {
    private val server = MockWebServer()
    private val session = testSession()
    private val repository: LibraryRepository

    init {
        val retrofit = retrofit(httpClient(session))
        repository =
            LibraryRepository(
                retrofit.create(LibraryApi::class.java),
                retrofit.create(CatalogueApi::class.java),
                retrofit.create(ReadingApi::class.java),
            )
        session.signedIn(server.base(), "tok-1", "reader")
    }

    @AfterEach
    fun stop() = server.shutdown()

    /** Answers by path, since the shelves are asked for all at once and arrive in no set order. */
    private fun answer(routes: Map<String, MockResponse>) {
        server.dispatcher =
            object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse =
                    routes[request.requestUrl?.encodedPath] ?: MockResponse().setResponseCode(404)
            }
    }

    @Test
    fun `every shelf is asked for the open library, and one that fails leaves the rest`() {
        answer(
            mapOf(
                "/api/continuing" to json("""{"items":[$HALO]}"""),
                "/api/up-next" to json(UP_NEXT),
                "/api/new-arrivals" to json("""{"items":[]}"""),
                "/api/series-shelf" to envelope(500, "internal", "The shelf broke."),
                "/api/suggestions" to json("""{"items":[$HALO]}"""),
            ),
        )
        val shelves = runBlocking { repository.shelves("lib-1") }
        assertEquals(listOf("Zenda: Osra"), shelves.continuing.map { it.title })
        assertEquals(0.2, shelves.continuing.single().progress)
        assertEquals(
            "Sherlock Holmes",
            shelves.upNext
                .single()
                .series.name,
        )
        assertTrue(shelves.series.isEmpty())
        assertEquals("The shelf broke.", shelves.problem)
        repeat(SHELVES) {
            val asked = server.takeRequest().requestUrl!!
            assertEquals("lib-1", asked.queryParameter("library_id"), asked.encodedPath)
        }
    }

    @Test
    fun `a book page reads what the server answers, and leaves what it does not show`() {
        answer(mapOf("/api/books/906e" to json(BOOK)))
        val book = runBlocking { repository.book("906e") }.ready()
        assertEquals("Tales of the North", book.series.single().name)
        assertEquals("1", book.series.single().position)
        assertEquals(listOf("Sam Carter"), book.narrators)
        assertEquals("Jack London", book.authorLinks.single().name)
        assertEquals(0.0, book.myRating?.rating)
        assertFalse(book.finished)
        assertEquals("Audiobook · 1h 05m · 1903", facts(book))
    }

    @Test
    fun `marking a book read shows what the server left, and clears giving up`() {
        answer(mapOf("/api/books/906e" to json(BOOK)))
        val book = runBlocking { repository.book("906e") }.ready().copy(didNotFinish = true)
        answer(
            mapOf(
                "/api/books/906e/finished" to
                    json("""{"finished":true,"finished_at":"2026-09-06T12:00:00Z","times_finished":2}"""),
            ),
        )
        val read = runBlocking { repository.finished(book, read = true) }.ready()
        assertTrue(read.finished)
        assertEquals(2, read.timesFinished)
        assertFalse(read.didNotFinish)
        server.takeRequest()
        assertEquals("POST", server.takeRequest().method)
    }

    @Test
    fun `a rating taken away is sent as null, and a refusal says why`() {
        answer(mapOf("/api/books/906e" to json(BOOK)))
        val book = runBlocking { repository.book("906e") }.ready()
        server.takeRequest()
        answer(mapOf("/api/books/906e/rating" to json("""{"rating":0}""")))
        runBlocking { repository.rated(book, null) }
        val sent = server.takeRequest()
        assertEquals("PUT", sent.method)
        assertEquals("""{"rating":null}""", sent.body.readUtf8())

        answer(mapOf("/api/books/906e/dnf" to envelope(403, "forbidden", "Not yours to change.")))
        assertEquals(Load.Failed("Not yours to change."), runBlocking { repository.gaveUp(book, gaveUp = true) })
    }

    @Test
    fun `an author page is the author and their books, asked together`() {
        answer(AUTHOR_ROUTES)
        val page = runBlocking { repository.author("p1") }
        assertIs<Load.Ready<AuthorPage>>(page)
        assertEquals("Jack London", page.value.author.name)
        assertEquals(1, page.value.author.books)
        assertEquals(
            "e1",
            page.value.books
                .single()
                .editionId,
        )
        val asked = List(server.requestCount) { server.takeRequest().requestUrl!!.encodedPath }
        assertEquals(setOf("/api/authors/p1", "/api/authors/p1/books"), asked.toSet())
    }

    @Test
    fun `search asks the shelf, the authors, the narrators and the series, and answers with all four`() {
        answer(
            mapOf(
                "/api/search" to json(SHELF_HIT),
                "/api/authors" to json("""{"items":[{"id":"p1","name":"Jack London"}]}"""),
                "/api/narrators" to json("""{"items":[{"id":"p2","name":"Morgan Blake"}]}"""),
                "/api/series" to json(SERIES_HIT),
            ),
        )
        val found = runBlocking { repository.search("london") }.ready()
        assertEquals("e1", found.shelf.single().editionId)
        assertEquals("Jack London", found.authors.single().name)
        assertEquals("Morgan Blake", found.narrators.single().name)
        assertEquals(6, found.series.single().books)
        val asked = List(4) { server.takeRequest().requestUrl!! }.associateBy { it.encodedPath }
        assertEquals(setOf("/api/search", "/api/authors", "/api/narrators", "/api/series"), asked.keys)
        assertEquals("london", asked.getValue("/api/series").queryParameter("q"))
    }

    private fun <T> Load<T>.ready(): T = assertIs<Load.Ready<T>>(this).value

    private companion object {
        const val SHELVES = 5

        const val AUTHOR_BOOKS =
            """{"items":[{"id":"w1","title":"The Call of the Wild","state":"have","formats":["ebook"],""" +
                """"edition_id":"e1","series":"The Call of the Wild","series_id":"s1"}]}"""

        val AUTHOR_ROUTES =
            mapOf(
                "/api/authors/p1" to json("""{"id":"p1","name":"Jack London","books":1}"""),
                "/api/authors/p1/books" to json(AUTHOR_BOOKS),
            )

        const val SHELF_HIT =
            """{"items":[{"edition_id":"e1","work_id":"w1","format":"ebook","title":"Martin Eden"}]}"""

        const val SERIES_HIT =
            """{"items":[{"id":"s1","name":"The Call of the Wild","person_id":"p1",""" +
                """"author_name":"Jack London","books":6}]}"""

        const val HALO =
            """{"id":"545d","library_id":"lib-1","title":"Zenda: Osra","format":"audiobook",""" +
                """"runtime_seconds":45691,"cover_url":"/api/assets/25e1","progress_pct":0.2}"""

        const val UP_NEXT =
            """{"items":[{"series":{"id":"757b","name":"Sherlock Holmes"},"position":"15.1",""" +
                """"work_id":"a24b","title":"The Maracot Deep",""" +
                """"cover_url":"/api/works/a24b/cover"}]}"""

        // A book page as the server answers it, with fields the app does not read.
        const val BOOK =
            """{"id":"906e","library_id":"lib-1","title":"The Call of the Wild","format":"audiobook",""" +
                """"runtime_seconds":3898,"authors":["Jack London"],"narrators":["Sam Carter"],""" +
                """"author_links":[{"id":"6596","name":"Jack London"}],"status":"confirmed","confidence":1,""" +
                """"hardcover":{"state":"linked","book_id":1001},"my_rating":{"rating":0},""" +
                """"subtitle":"A Tale of the Klondike","published_year":1903,""" +
                """"series":[{"id":"6b46","name":"Tales of the North","position":"1"}],"can_edit":true}"""
    }
}

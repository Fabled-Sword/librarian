package com.fabledsword.librarian.reader

import org.junit.jupiter.api.Test
import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.atan2
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertTrue

class CurlGeometryTest {
    private val leaf = Leaf(100f, 300f)

    private fun near(
        want: Vec,
        got: Vec,
    ) {
        assertTrue(abs(want.x - got.x) < EPS && abs(want.y - got.y) < EPS, "want $want, got $got")
    }

    private fun near(
        want: Float,
        got: Float,
    ) = assertEquals(want, got, EPS)

    /** A polygon's area (the shoelace formula). */
    private fun area(shape: List<Vec>): Float =
        abs(
            shape.indices
                .sumOf { i ->
                    shape[i].let { a ->
                        shape[(i + 1) % shape.size].let { b -> (a.x * b.y - b.x * a.y).toDouble() }
                    }
                }.toFloat(),
        ) /
            2f

    @Test
    fun `the page's grabbed point is drawn where the finger has taken it, straight or slanted`() {
        val grab = Vec(100f, 150f)
        for (edge in listOf(Vec(40f, 150f), Vec(0f, 150f), Vec(40f, 130f), Vec(98f, 150f))) {
            val curl = assertNotNull(curlFor(grab, edge, maxRadius = 10f))
            near(edge, curl.place(grab))
        }
    }

    @Test
    fun `the roll begins as a crease and grows as fast as the turn to its full radius`() {
        val small = assertNotNull(curlFor(Vec(100f, 0f), Vec(97f, 0f), maxRadius = 10f))
        near(3f, small.radius)
        val large = assertNotNull(curlFor(Vec(100f, 0f), Vec(80f, 0f), maxRadius = 10f))
        near(10f, large.radius)
    }

    @Test
    fun `a short turn leaves the page's edge on the back of the roll, a long one past it`() {
        val pi = PI.toFloat()
        val r = 10f
        for (distance in listOf(10f, 20f, 31f, pi * r, 50f)) {
            val s = grabbedAt(distance, r)
            val curl = Curl(Vec(0f, 0f), Vec(1f, 0f), r)
            assertEquals(distance, s - curl.seenAt(s), EPS)
            assertTrue(s >= pi * r / 2f, "the edge is never on the roll's hidden front ($distance → $s)")
        }
        assertTrue(grabbedAt(10f, r) < pi * r)
        assertTrue(grabbedAt(50f, r) > pi * r)
    }

    @Test
    fun `the page lies flat until it is taken across, and is never pulled off to the right`() {
        assertNull(curlFor(Vec(100f, 0f), Vec(100f, 0f), maxRadius = 10f))
        assertNull(curlFor(Vec(100f, 0f), Vec(120f, 0f), maxRadius = 10f))
    }

    @Test
    fun `a steep drag tilts the page no further than the limit`() {
        // The top corner dragged far down the page, and the bottom one far up it.
        val down = assertNotNull(curlFor(Vec(100f, 0f), Vec(90f, 200f), maxRadius = 10f))
        near(-MAX_TILT, atan2(down.normal.y, down.normal.x))
        val up = assertNotNull(curlFor(Vec(100f, 300f), Vec(90f, 100f), maxRadius = 10f))
        near(MAX_TILT, atan2(up.normal.y, up.normal.x))
    }

    @Test
    fun `seen from above the roll rises to its radius and the page past it lies mirrored back`() {
        val curl = Curl(Vec(40f, 0f), Vec(1f, 0f), radius = 10f)
        val pi = PI.toFloat()
        near(-5f, curl.seenAt(-5f))
        near(10f, curl.seenAt(pi * 5f))
        near(0f, curl.seenAt(pi * 10f))
        near(-5f, curl.seenAt(pi * 10f + 5f))
    }

    @Test
    fun `the page is cut into its parts by distance past the axis`() {
        val curl = Curl(Vec(40f, 0f), Vec(1f, 0f), radius = 10f)
        near(40f * 300f, area(curl.part(leaf, Float.NEGATIVE_INFINITY, 0f)))
        near(60f * 300f, area(curl.part(leaf, 0f, Float.POSITIVE_INFINITY)))
        near(10f * 300f, area(curl.part(leaf, 10f, 20f)))
        assertTrue(curl.part(leaf, 70f, 80f).isEmpty())
        val slanted = Curl(Vec(50f, 150f), Vec(0.8f, 0.6f), radius = 10f)
        val whole = area(slanted.part(leaf, Float.NEGATIVE_INFINITY, Float.POSITIVE_INFINITY))
        val halves =
            area(slanted.part(leaf, Float.NEGATIVE_INFINITY, 0f)) +
                area(slanted.part(leaf, 0f, Float.POSITIVE_INFINITY))
        near(100f * 300f, whole)
        assertEquals(whole, halves, 1f)
    }

    @Test
    fun `the roll's bands run over its back into each other, each placed as the roll places it`() {
        val curl = Curl(Vec(40f, 0f), Vec(1f, 0f), radius = 10f)
        val pi = PI.toFloat()
        val bands = curl.rollBands(8, overlap = 1f)
        near(pi * 5f, bands.first().from)
        near(pi * 10f, bands.last().to)
        bands.zipWithNext().forEach { (a, b) -> assertTrue(a.to > b.from, "$a should run into $b") }
        bands.forEach { band ->
            assertTrue(band.scale < 0f, "the back of the roll is seen mirrored")
            near(curl.seenAt(band.from), band.seen(band.from))
            near(curl.seenAt(band.to), band.seen(band.to))
        }
        val touching = curl.rollBands(8, overlap = 0f)
        assertEquals(touching.dropLast(1).map { it.to }, touching.drop(1).map { it.from })
    }

    @Test
    fun `the roll's front rises from the flat to its crest, unmirrored`() {
        val curl = Curl(Vec(40f, 0f), Vec(1f, 0f), radius = 10f)
        val pi = PI.toFloat()
        val bands = curl.frontBands(4, overlap = 1f)
        near(0f, bands.first().from)
        near(pi * 5f, bands.last().to)
        bands.zipWithNext().forEach { (a, b) -> assertTrue(a.to > b.from) }
        bands.forEach { band ->
            assertTrue(band.scale > 0f, "the front of the roll is the page's own face")
            near(curl.seenAt(band.from), band.seen(band.from))
            near(curl.seenAt(band.to), band.seen(band.to))
        }
    }

    @Test
    fun `the flap is the page past the roll, mirrored back`() {
        val curl = Curl(Vec(40f, 0f), Vec(1f, 0f), radius = 10f)
        val flap = curl.flapBand()
        for (s in listOf(PI.toFloat() * 10f, 40f, 55f)) near(curl.seenAt(s), flap.seen(s))
        // Begun under the roll, it is still the same mirror: the fold leaves no line.
        val under = curl.flapBand(overlap = 2f)
        near(PI.toFloat() * 10f - 2f, under.from)
        near(2f, under.seen(under.from))
        for (s in listOf(PI.toFloat() * 10f, 40f, 55f)) near(flap.seen(s), under.seen(s))
    }

    @Test
    fun `a band's matrix carries the page's picture where the band places the page, slanted too`() {
        val curl = Curl(Vec(50f, 150f), Vec(0.8f, 0.6f), radius = 10f)
        for (band in curl.rollBands(4, overlap = 1f) + curl.flapBand() + Band.FLAT) {
            val m = curl.carry(band)
            for (p in listOf(Vec(0f, 0f), Vec(100f, 0f), Vec(70f, 170f), Vec(20f, 300f))) {
                near(curl.placeBy(band, p), Vec(m[0] * p.x + m[1] * p.y + m[4], m[2] * p.x + m[3] * p.y + m[5]))
            }
        }
        near(Vec(70f, 170f), curl.placeBy(Band.FLAT, Vec(70f, 170f)))
    }

    @Test
    fun `a turn always takes a corner, the top one only when begun near the top`() {
        assertEquals(Vec(100f, 0f), grabFor(leaf, 50f))
        assertEquals(Vec(100f, 300f), grabFor(leaf, 150f))
        assertEquals(Vec(100f, 300f), grabFor(leaf, 280f))
    }

    @Test
    fun `turning back the page comes over with its roll under the finger`() {
        val bottom = Vec(100f, 300f)
        assertEquals(70f, edgeFor(leaf, Way.On, Vec(70f, 10f), bottom).x)
        assertEquals(40f, edgeFor(leaf, Way.Back, Vec(70f, 10f), bottom).x)
        // At either end of a turn the page is wholly off the screen, or lying flat.
        near(Vec(-leaf.width, 300f), edgeFor(leaf, Way.Back, Vec(turnedX(leaf, Way.Back), 300f), bottom))
        near(Vec(leaf.width, 300f), edgeFor(leaf, Way.Back, Vec(flatX(leaf), 300f), bottom))
        assertEquals(-leaf.width, edgeFor(leaf, Way.On, Vec(turnedX(leaf, Way.On), 300f), bottom).x)
    }

    @Test
    fun `the corner rises off the page as it comes over, and lies down at either end`() {
        val bottom = grabFor(leaf, 280f)
        val top = grabFor(leaf, 10f)
        val half = (flatX(leaf) + turnedX(leaf, Way.On)) / 2f
        near(300f - leaf.height * LIFT, edgeFor(leaf, Way.On, Vec(half, 300f), bottom).y)
        near(leaf.height * LIFT, edgeFor(leaf, Way.On, Vec(half, 0f), top).y)
        near(300f, edgeFor(leaf, Way.On, Vec(flatX(leaf), 300f), bottom).y)
        near(300f, edgeFor(leaf, Way.On, Vec(turnedX(leaf, Way.On), 300f), bottom).y)
        // A drag straight across the middle of the page turns it at a slant.
        val curl = assertNotNull(curlFor(bottom, edgeFor(leaf, Way.On, Vec(half, 300f), bottom), maxRadius = 20f))
        assertTrue(atan2(curl.normal.y, curl.normal.x) > 0.1f)
    }

    @Test
    fun `a turn let go of completes past the middle, or on a fling its way, and falls back otherwise`() {
        assertTrue(completes(Way.On, leaf, fingerX = 30f, velocityX = 0f, fling = 1000f))
        assertFalse(completes(Way.On, leaf, fingerX = 70f, velocityX = 0f, fling = 1000f))
        assertTrue(completes(Way.On, leaf, fingerX = 70f, velocityX = -5000f, fling = 1000f))
        assertFalse(completes(Way.On, leaf, fingerX = 30f, velocityX = 5000f, fling = 1000f))
        assertTrue(completes(Way.Back, leaf, fingerX = 70f, velocityX = 0f, fling = 1000f))
        assertFalse(completes(Way.Back, leaf, fingerX = 30f, velocityX = 0f, fling = 1000f))
        assertTrue(completes(Way.Back, leaf, fingerX = 30f, velocityX = 5000f, fling = 1000f))
    }

    @Test
    fun `a spread turns the page on the side it turns, hinged at the spine`() {
        assertEquals(Leaf(400f, 300f), Spread(spine = 600f, width = 1000f, mirrored = false).leaf(300f))
        assertEquals(Leaf(600f, 300f), Spread(spine = 600f, width = 1000f, mirrored = true).leaf(300f))
    }

    @Test
    fun `a spread's page lands flat over the other page, mirrored about the spine`() {
        // The roll is whole for most of the turn and flattens as it lands.
        near(1f, landing(leaf, flatX(leaf)))
        near(1f, landing(leaf, -50f))
        near(0.5f, landing(leaf, -75f))
        near(0f, landing(leaf, turnedX(leaf, Way.On)))

        // Landed, every point of the page lies where the spine mirrors it
        // to: none of the other page is left showing by the spine.
        val bottom = grabFor(leaf, 300f)
        val landed = Vec(turnedX(leaf, Way.On), 300f)
        val curl = assertNotNull(curlFor(bottom, edgeFor(leaf, Way.On, landed, bottom), maxRadius = 1f))
        for (x in listOf(10f, 50f, 100f)) near(Vec(-x, 150f), curl.place(Vec(x, 150f)))
    }

    private companion object {
        const val EPS = 0.01f
    }
}

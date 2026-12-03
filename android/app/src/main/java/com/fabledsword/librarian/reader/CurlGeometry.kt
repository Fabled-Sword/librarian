package com.fabledsword.librarian.reader

import kotlin.math.PI
import kotlin.math.atan2
import kotlin.math.cos
import kotlin.math.hypot
import kotlin.math.min
import kotlin.math.sin

// THE PAGE CURL'S GEOMETRY: a page wrapped around a
// cylinder, its edge where the finger is, as harism/android_page_curl
// models it (position, direction, radius). Plain arithmetic, so it is tested
// on the JVM; PageTurn draws what it says.
//
// The page lies flat; the part past the roll's axis is lifted and wrapped
// around a cylinder of radius r over it, and what is left of it lies flat
// again, upside down, over the page. A point of the page is placed by its
// distance s past the axis, along the direction the curl opens to:
//
//   s < 0          flat, where it was
//   0 ≤ s ≤ πr     on the roll, seen from above at r·sin(s/r) past the axis
//   s > πr         turned over, lying at πr − s: mirrored back across it
//
// Seen from straight above only the back of the roll shows: its front is on
// the inside. So the bend drawn is the stretch s in [πr/2, πr], the back of
// the page, and the stretch before it is hidden under it.

/** A point, or a direction, on the screen. */
data class Vec(
    val x: Float,
    val y: Float,
) {
    operator fun plus(o: Vec) = Vec(x + o.x, y + o.y)

    operator fun minus(o: Vec) = Vec(x - o.x, y - o.y)

    operator fun times(k: Float) = Vec(x * k, y * k)

    infix fun dot(o: Vec) = x * o.x + y * o.y

    fun length() = hypot(x, y)
}

/**
 * The roll: [axis] is a point on the line where the page leaves the flat,
 * [normal] the unit direction the lifted part lies (to the right for a page
 * being turned on), [radius] the roll's.
 */
data class Curl(
    val axis: Vec,
    val normal: Vec,
    val radius: Float,
) {
    /** How far past the axis a point of the page is. */
    fun past(p: Vec): Float = (p - axis) dot normal

    /** Where a point of the page is seen once curled. */
    fun place(p: Vec): Vec {
        val s = past(p)
        return p + normal * (seenAt(s) - s)
    }

    /** How far past the axis a point [s] along the page is seen from above. */
    fun seenAt(s: Float): Float =
        when {
            s <= 0f -> s
            s <= PI.toFloat() * radius -> radius * sin(s / radius)
            else -> PI.toFloat() * radius - s
        }
}

/** The page as the curl sees it: its width and height, its top left at the origin. */
data class Leaf(
    val width: Float,
    val height: Float,
) {
    val corners get() = listOf(Vec(0f, 0f), Vec(width, 0f), Vec(width, height), Vec(0f, height))
}

/**
 * The roll that puts the page's [grab] point at [edge], or null while the
 * page lies flat. Its radius grows with the turn up to [maxRadius] — as fast
 * as the turn, so the roll is round almost at once yet begins as a crease rather
 * than a jump. While the turn is shorter than half the roll, the page's
 * edge is still on the roll, lifted over; past it, the edge lies on the
 * part turned over. The tilt is held to [MAX_TILT] so the page is not
 * wrenched off its spine.
 */
fun curlFor(
    grab: Vec,
    edge: Vec,
    maxRadius: Float,
): Curl? {
    val delta = grab - edge
    val tilt = atan2(delta.y, delta.x).coerceIn(-MAX_TILT, MAX_TILT)
    val normal = Vec(cos(tilt), sin(tilt))
    val distance = delta dot normal
    if (distance < MIN_TURN) return null
    val radius = min(maxRadius, distance * GROWTH)
    return Curl(grab - normal * grabbedAt(distance, radius), normal, radius)
}

/**
 * How far past the axis the grabbed point is, for it to be seen [distance]
 * short of where it lay, on a roll of [radius]: s with s − seen(s) =
 * distance. Turned over (distance ≥ πr), seen(s) = πr − s, so s = (d + πr)/2;
 * on the roll, s − r·sin(s/r) = d, which only grows with s, so it is halved
 * down to.
 */
fun grabbedAt(
    distance: Float,
    radius: Float,
): Float {
    val pi = PI.toFloat()
    if (distance >= pi * radius) return (distance + pi * radius) / 2f
    var low = 0f
    var high = pi
    repeat(HALVINGS) {
        val u = (low + high) / 2f
        if (u - sin(u) < distance / radius) low = u else high = u
    }
    return radius * (low + high) / 2f
}

/**
 * The part of the page between [from] and [to] past the curl's axis, as a
 * polygon on the page (Sutherland–Hodgman, a convex page clipped by two
 * lines); empty when none of the page is there.
 */
fun Curl.part(
    leaf: Leaf,
    from: Float,
    to: Float,
): List<Vec> {
    var shape = leaf.corners
    if (from > Float.NEGATIVE_INFINITY) shape = clip(shape) { past(it) - from }
    if (to < Float.POSITIVE_INFINITY) shape = clip(shape) { to - past(it) }
    return shape
}

/**
 * The polygon [shape] cut to where [inside] is at least 0. [inside] is a
 * signed distance, so the cut lands on the line exactly.
 */
fun clip(
    shape: List<Vec>,
    inside: (Vec) -> Float,
): List<Vec> {
    if (shape.isEmpty()) return shape
    val out = mutableListOf<Vec>()
    for (i in shape.indices) {
        val a = shape[i]
        val b = shape[(i + 1) % shape.size]
        val da = inside(a)
        val db = inside(b)
        if (da >= 0f) out += a
        if ((da >= 0f) != (db >= 0f)) out += a + (b - a) * (da / (da - db))
    }
    return if (out.size < MIN_SIDES) emptyList() else out
}

/**
 * One stretch of the turned page drawn as a whole: the page between
 * [from] and [to] past the axis, seen at [seenFrom] to [seenTo], so it is
 * stretched (or mirrored) along the curl's normal by a straight line.
 */
data class Band(
    val from: Float,
    val to: Float,
    val seenFrom: Float,
    val seenTo: Float,
) {
    /** How much the band is stretched along the normal: negative when mirrored. */
    val scale get() = if (to == from) 1f else (seenTo - seenFrom) / (to - from)

    /** Where [s] past the axis is seen, by this band's straight line. */
    fun seen(s: Float) = seenFrom + (s - from) * scale

    companion object {
        /** Unchanged: the page where it lies. */
        val FLAT = Band(0f, 1f, 0f, 1f)
    }
}

/**
 * Where [band] carries a point [p] of the page: moved along the normal only,
 * to band.seen of how far past the axis it is.
 */
fun Curl.placeBy(
    band: Band,
    p: Vec,
): Vec {
    val s = past(p)
    return p + normal * (band.seen(s) - s)
}

/**
 * [placeBy] as an affine map, for a picture of the page to be drawn through:
 * [a, b, c, d, tx, ty], carrying (x, y) to (a·x + b·y + tx, c·x + d·y + ty).
 * Unchanged across the normal, stretched (or mirrored) along it.
 */
fun Curl.carry(band: Band): FloatArray {
    val n = normal
    val k = band.scale - 1f
    val shift = band.seen(0f) - k * (axis dot n)
    val skew = k * n.x * n.y
    return floatArrayOf(1f + k * n.x * n.x, skew, skew, 1f + k * n.y * n.y, n.x * shift, n.y * shift)
}

/**
 * The back of the roll in [count] bands from its crest (s = πr/2, seen r
 * past the axis) over its top (s = πr, seen at the axis), each running
 * [overlap] along the page into its neighbours, so the edges where two meet leave
 * no hairline.
 */
fun Curl.rollBands(
    count: Int,
    overlap: Float,
): List<Band> {
    val half = PI.toFloat() / 2f
    return (0 until count).map { i ->
        val a = radius * (half + half * i / count)
        val b = radius * (half + half * (i + 1) / count)
        val from = if (i == 0) a else a - overlap
        val to = if (i == count - 1) b else b + overlap
        Band(from, to, seenAt(from), seenAt(to))
    }
}

/**
 * The front of the roll in [count] bands from where it leaves the flat
 * (s = 0) up to its crest (s = πr/2, seen r past the axis): the page's own
 * face, rising, seen squeezed. It shows where the turn is short enough that
 * the back of the roll does not cover it.
 */
fun Curl.frontBands(
    count: Int,
    overlap: Float,
): List<Band> {
    val half = PI.toFloat() / 2f
    return (0 until count).map { i ->
        val a = radius * half * i / count
        val b = radius * half * (i + 1) / count
        val from = if (i == 0) a else a - overlap
        val to = if (i == count - 1) b else b + overlap
        Band(from, to, seenAt(from), seenAt(to))
    }
}

/**
 * The page turned over past the roll: mirrored back across it. It begins
 * [overlap] back on the roll, placed as the flap would be, so the roll drawn
 * over it leaves no hairline where the two meet.
 */
fun Curl.flapBand(overlap: Float = 0f): Band {
    val start = PI.toFloat() * radius
    return Band(start - overlap, start + 1f, overlap, -1f)
}

/** How far the page tilts at most as it turns: about 30°. */
const val MAX_TILT = 0.52f

/**
 * How fast the roll grows with the turn: as round as the turn is long, at
 * most. Below 1/(π/2 − 1) ≈ 1.75 the grabbed edge is always on the back of
 * the roll or past it, never on its front, which is drawn only squeezed.
 */
private const val GROWTH = 1f

/** Halvings of the angle on the roll: well under a pixel. */
private const val HALVINGS = 24

/** Less of a turn than this and the page lies flat. */
private const val MIN_TURN = 1f

private const val MIN_SIDES = 3

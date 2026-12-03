package com.fabledsword.librarian.reader

import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.sin

// HOW A FINGER TURNS THE PAGE: where a turn takes hold of
// the page, where the finger puts its edge, and whether a turn let go of
// completes. CurlGeometry places the page from there.

/** A turn's direction: on to the next page, or back to the one before. */
enum class Way { On, Back }

/**
 * Where the turn takes hold of the page: a corner of its right edge (the
 * edge that turns for both ways, since the page turned back is the one
 * before, coming over from the left with that edge leading). The top one if
 * the finger went down in the top third, the bottom one otherwise. Always a
 * corner: a turn held by the middle of its edge folds straight down the
 * page and reads as a wipe.
 */
fun grabFor(
    leaf: Leaf,
    downY: Float,
): Vec = Vec(leaf.width, if (downY < leaf.height / CORNER_BAND) 0f else leaf.height)

/**
 * Where the page's turning edge is for a finger at [finger], the page held
 * by [grab]. Turning on, it is under the finger — the paper follows it.
 * Turning back the page comes in from off the screen, so the roll is under
 * the finger instead: the edge is as far left of the finger as the finger
 * is from the right edge.
 *
 * Either way the corner rises off the page as it comes over, and lies down
 * again as it lands — [LIFT] of the page's height at the middle of the
 * turn, toward the page's middle — so the page turns at a slant, for a
 * drag straight across as for a tap.
 */
fun edgeFor(
    leaf: Leaf,
    way: Way,
    finger: Vec,
    grab: Vec,
): Vec {
    val through = ((flatX(leaf) - finger.x) / (flatX(leaf) - turnedX(leaf, way))).coerceIn(0f, 1f)
    val toward = if (grab.y > leaf.height / 2f) -1f else 1f
    val y = finger.y + toward * leaf.height * LIFT * sin(PI.toFloat() * through)
    return when (way) {
        Way.On -> Vec(finger.x, y)
        Way.Back -> Vec(2 * finger.x - leaf.width, y)
    }
}

/**
 * Whether a turn let go of completes, by where the finger is and how fast
 * it was going across: a fling either way decides; otherwise past the
 * middle of the page does.
 */
fun completes(
    way: Way,
    leaf: Leaf,
    fingerX: Float,
    velocityX: Float,
    fling: Float,
): Boolean =
    when {
        abs(velocityX) >= fling -> if (way == Way.On) velocityX < 0f else velocityX > 0f
        way == Way.On -> fingerX < leaf.width / 2f
        else -> fingerX > leaf.width / 2f
    }

/** The finger's x at which the page lies flat, where it was, either way. */
fun flatX(leaf: Leaf): Float = leaf.width

/**
 * The finger's x at which a turn of [way] has the page wholly turned, off
 * the left of the screen: turning on, the edge (under the finger) a page's
 * width past the left; turning back, the edge is at 2x − width, so x = 0.
 */
fun turnedX(
    leaf: Leaf,
    way: Way,
): Float =
    when (way) {
        Way.On -> -leaf.width
        Way.Back -> 0f
    }

/**
 * Two pages side by side (docs/reader-bridge.md, `spread`): the [spine]'s x
 * on a page [width] wide, and which of the two turns. A spread turns one
 * page at a time, hinged at the spine, as a book does: turning on the
 * right-hand page comes over onto the left; turning back the left-hand one
 * comes over onto the right, which is the same turn [mirrored] about the
 * spine — so both are drawn as a turn on.
 */
data class Spread(
    val spine: Float,
    val width: Float,
    val mirrored: Boolean,
) {
    /** The page that turns, its hinge at its left (the spine) as a page turning on has it. */
    fun leaf(height: Float) = Leaf(if (mirrored) spine else width - spine, height)
}

/**
 * How round a spread's roll may be for a finger at [x], as a share of its
 * most: whole until the last [LAND_SHARE] of a page's width of the way, then
 * less, until the page lies flat on the other page as it lands — a roll still
 * round there would leave a strip by the spine uncovered.
 */
fun landing(
    leaf: Leaf,
    x: Float,
): Float = ((x - turnedX(leaf, Way.On)) / (leaf.width * LAND_SHARE)).coerceIn(0f, 1f)

/** Of a page's width, how far from landing a spread's roll begins to flatten. */
private const val LAND_SHARE = 0.5f

/** Thirds of the height: a turn begun in the top one takes the top corner. */
private const val CORNER_BAND = 3f

/** How far the corner rises off the page at the middle of a turn, as a share of its height. */
const val LIFT = 0.2f

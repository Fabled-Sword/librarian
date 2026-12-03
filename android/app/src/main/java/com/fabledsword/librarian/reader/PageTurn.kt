package com.fabledsword.librarian.reader

import android.graphics.Bitmap
import android.graphics.BitmapShader
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.LinearGradient
import android.graphics.Matrix
import android.graphics.Paint
import android.graphics.Path
import android.graphics.Shader
import kotlin.math.atan2
import kotlin.math.sqrt

/**
 * Draws a page being turned, as CurlGeometry places it.
 *
 * Every stretch of the page is an anti-aliased path filled with the page's
 * picture through a shader whose matrix carries the page to where that
 * stretch is seen: a clip would leave the slanted edges jagged on a
 * hardware canvas. Shadows are gradients, not blurs, which a hardware canvas
 * draws only from API 28.
 *
 * Kept and reused across frames: a turn draws every frame, and the
 * gradients are made once and only moved, not made again per frame.
 */
class PageTurn {
    private val picture = Paint(Paint.ANTI_ALIAS_FLAG or Paint.FILTER_BITMAP_FLAG)
    private val fill = Paint(Paint.ANTI_ALIAS_FLAG)
    private val shade = Paint(Paint.ANTI_ALIAS_FLAG)
    private val path = Path()
    private val matrix = Matrix()
    private val values = FloatArray(MATRIX_VALUES)
    private val shaders = HashMap<Bitmap, BitmapShader>()

    /**
     * On a spread, where a picture's points are on the turning page: the
     * front's and the back's ([backPage] the picture on it). Null for one
     * page, whose picture IS the page.
     */
    private var frontMap: Matrix? = null
    private var backMap: Matrix? = null
    private var backPage: Bitmap? = null
    private val shift = Matrix()
    private val mirror = Matrix()

    /**
     * The light across the roll, along a unit line from the axis to the
     * crest: seen from above, a point d past the axis faces the light at
     * an angle whose sine is √(1 − (d/r)²), front and back of the roll alike,
     * so one gradient shades both, darkest at the crest where it is edge-on.
     */
    private val roll =
        LinearGradient(
            0f,
            0f,
            1f,
            0f,
            IntArray(ROLL_STOPS) { black(ROLL_DARK * (1f - sqrt(1f - stop(it) * stop(it)))) },
            FloatArray(ROLL_STOPS) { stop(it) },
            Shader.TileMode.CLAMP,
        )
    private val falloff = LinearGradient(0f, 0f, 1f, 0f, Color.BLACK, Color.TRANSPARENT, Shader.TileMode.CLAMP)

    /**
     * One frame of a turn of one page of a [spread]. [sheet] pictures both
     * pages being left; [back] the spread being turned to (null if it could
     * not be pictured: the turning page's back is then plain paper). The
     * page not turning stays as [sheet] has it until the turning one lands
     * on it; the page beneath the turning one is the live WebView.
     */
    fun drawSpread(
        canvas: Canvas,
        spread: Spread,
        leaf: Leaf,
        curl: Curl?,
        sheet: Bitmap?,
        back: Bitmap?,
        paper: Int,
        maxRadius: Float,
    ) {
        if (curl == null) {
            sheet?.let { canvas.drawBitmap(it, 0f, 0f, null) }
            return
        }
        if (sheet != null) {
            canvas.save()
            if (spread.mirrored) {
                canvas.clipRect(spread.spine, 0f, spread.width, leaf.height)
            } else {
                canvas.clipRect(0f, 0f, spread.spine, leaf.height)
            }
            canvas.drawBitmap(sheet, 0f, 0f, null)
            canvas.restore()
        }
        // Into the turning page's own frame: its hinge, the spine, at x = 0,
        // turning on toward negative x — mirrored on the screen turning back.
        // A picture's x is carried into that frame by a shift (the page as it
        // lies) or a mirror about the spine (the page as it lands over).
        shift.setTranslate(-spread.spine, 0f)
        mirror.setScale(-1f, 1f)
        mirror.postTranslate(spread.spine, 0f)
        canvas.save()
        canvas.translate(spread.spine, 0f)
        if (spread.mirrored) canvas.scale(-1f, 1f)
        frontMap = if (spread.mirrored) mirror else shift
        backMap = if (spread.mirrored) shift else mirror
        backPage = back
        try {
            draw(canvas, leaf, curl, sheet, null, Way.On, paper, maxRadius)
        } finally {
            frontMap = null
            backMap = null
            backPage = null
            canvas.restore()
        }
    }

    /**
     * One frame of a turn. [sheet] is the page turning: the one being left
     * when turning on, the one before when turning back (null if it could
     * not be pictured: its back is then plain paper). [under] is the page
     * it uncovers when that is a picture — turning back, the page being
     * left; turning on the live page shows through instead. [paper] is the
     * page's own colour, which the back of the sheet is.
     */
    fun draw(
        canvas: Canvas,
        leaf: Leaf,
        curl: Curl?,
        sheet: Bitmap?,
        under: Bitmap?,
        way: Way,
        paper: Int,
        maxRadius: Float,
    ) {
        if (curl == null) {
            // Lying flat: turning on, the sheet not yet lifted, all of it;
            // turning back, the sheet come down over the live page, nothing.
            if (way == Way.On) sheet?.let { canvas.drawBitmap(it, 0f, 0f, null) }
            return
        }
        // Beyond the roll the page beneath lies uncovered. Within it,
        // turning back, the live page stands for the sheet's rising front.
        if (under != null) drawPart(canvas, leaf, curl, curl.radius, Float.POSITIVE_INFINITY, under, Band.FLAT)
        if (way == Way.On && sheet != null) {
            // Turning on, the sheet: flat where it still lies, then rising
            // into the roll. Turning back the live page is that, already turned.
            drawPart(canvas, leaf, curl, Float.NEGATIVE_INFINITY, 0f, sheet, Band.FLAT)
            for (band in curl.frontBands(FRONT_BANDS, OVERLAP_PX)) {
                drawPart(canvas, leaf, curl, band.from, band.to, sheet, band)
                rollShade(canvas, curl)
            }
        }
        val strength = (curl.radius / maxRadius).coerceIn(0f, 1f)
        val cast = curl.radius * CAST_WIDTH
        if (outline(curl, curl.part(leaf, curl.radius, curl.radius + cast), Band.FLAT)) {
            fade(canvas, curl, curl.radius, cast, CAST_DARK * strength)
        }
        // The turned-over part lies flat, facing the light as the top of the
        // roll does where it meets it: no shade of its own, or the fold shows
        // as a line across the page (on a spread).
        // It runs a little under the roll, which is drawn over it.
        back(canvas, leaf, curl, curl.flapBand(OVERLAP_PX), Float.POSITIVE_INFINITY, sheet, paper)
        for (band in curl.rollBands(ROLL_BANDS, OVERLAP_PX)) {
            back(canvas, leaf, curl, band, band.to, sheet, paper)
            rollShade(canvas, curl)
        }
    }

    /**
     * The page between [from] and [to] past the axis, drawn from [bitmap]
     * carried by [band]; leaves its outline in [path].
     */
    private fun drawPart(
        canvas: Canvas,
        leaf: Leaf,
        curl: Curl,
        from: Float,
        to: Float,
        bitmap: Bitmap,
        band: Band,
    ) {
        if (!outline(curl, curl.part(leaf, from, to), band)) return
        picture.shader = shaderFor(bitmap).also { it.setLocalMatrix(carry(curl, band, frontMap)) }
        picture.alpha = OPAQUE
        canvas.drawPath(path, picture)
    }

    /**
     * The back of the sheet over [band], to [to] past the axis: the paper,
     * and the page's words showing faintly through it, mirrored. Leaves its
     * outline in [path] for the shade over it.
     */
    private fun back(
        canvas: Canvas,
        leaf: Leaf,
        curl: Curl,
        band: Band,
        to: Float,
        sheet: Bitmap?,
        paper: Int,
    ) {
        if (!outline(curl, curl.part(leaf, band.from, to), band)) return
        fill.color = paper
        canvas.drawPath(path, fill)
        val next = backPage
        when {
            // A spread: the back of the turning page is the page it lands as.
            next != null -> {
                picture.shader = shaderFor(next).also { it.setLocalMatrix(carry(curl, band, backMap)) }
                picture.alpha = OPAQUE
                canvas.drawPath(path, picture)
            }
            sheet != null -> {
                picture.shader = shaderFor(sheet).also { it.setLocalMatrix(carry(curl, band, frontMap)) }
                picture.alpha = (GHOST * OPAQUE).toInt()
                canvas.drawPath(path, picture)
            }
        }
    }

    /** The light across the roll, over the stretch of it just outlined in [path]. */
    private fun rollShade(
        canvas: Canvas,
        curl: Curl,
    ) {
        if (path.isEmpty) return
        shade.shader = roll.also { it.setLocalMatrix(along(curl, 0f, curl.radius)) }
        shade.alpha = OPAQUE
        canvas.drawPath(path, shade)
    }

    /**
     * Over the outline in [path]: a shade along the normal, [dark] at [from]
     * past the axis and gone [length] further (negative: back toward the
     * axis), clear beyond.
     */
    private fun fade(
        canvas: Canvas,
        curl: Curl,
        from: Float,
        length: Float,
        dark: Float,
    ) {
        if (path.isEmpty || length == 0f) return
        shade.shader = falloff.also { it.setLocalMatrix(along(curl, from, length)) }
        shade.alpha = (dark.coerceIn(0f, 1f) * OPAQUE).toInt()
        canvas.drawPath(path, shade)
    }

    /** A unit gradient's matrix: x = 0 at [from] past the axis, x = 1 [length] further along the normal. */
    private fun along(
        curl: Curl,
        from: Float,
        length: Float,
    ): Matrix {
        val origin = curl.axis + curl.normal * from
        matrix.setScale(length, 1f)
        matrix.postRotate(Math.toDegrees(atan2(curl.normal.y, curl.normal.x).toDouble()).toFloat())
        matrix.postTranslate(origin.x, origin.y)
        return matrix
    }

    /** [shape], a part of the page, carried by [band] into [path]; false when there is none. */
    private fun outline(
        curl: Curl,
        shape: List<Vec>,
        band: Band,
    ): Boolean {
        path.rewind()
        if (shape.isEmpty()) return false
        shape.forEachIndexed { i, p ->
            val seen = curl.placeBy(band, p)
            if (i == 0) path.moveTo(seen.x, seen.y) else path.lineTo(seen.x, seen.y)
        }
        path.close()
        return true
    }

    /** [Curl.carry] as a Matrix, after [map] carries a picture's points onto the page. */
    private fun carry(
        curl: Curl,
        band: Band,
        map: Matrix?,
    ): Matrix {
        val m = curl.carry(band)
        values[Matrix.MSCALE_X] = m[A]
        values[Matrix.MSKEW_X] = m[B]
        values[Matrix.MTRANS_X] = m[TX]
        values[Matrix.MSKEW_Y] = m[C]
        values[Matrix.MSCALE_Y] = m[D]
        values[Matrix.MTRANS_Y] = m[TY]
        values[Matrix.MPERSP_0] = 0f
        values[Matrix.MPERSP_1] = 0f
        values[Matrix.MPERSP_2] = 1f
        matrix.setValues(values)
        map?.let(matrix::preConcat)
        return matrix
    }

    /** One shader a picture, kept: a frame draws a band at a time from one picture or two. */
    private fun shaderFor(bitmap: Bitmap): BitmapShader {
        if (bitmap !in shaders && shaders.size >= SHADERS_KEPT) shaders.clear()
        return shaders.getOrPut(bitmap) { BitmapShader(bitmap, Shader.TileMode.CLAMP, Shader.TileMode.CLAMP) }
    }

    private companion object {
        const val ROLL_BANDS = 16

        /** The pictures a turn draws from: the page being left, the spread turned to, and one to spare. */
        const val SHADERS_KEPT = 3
        const val FRONT_BANDS = 8

        /** How far each band of the roll runs into the next, so their shared edges leave no hairline. */
        const val OVERLAP_PX = 1.5f

        /** How much of the page's words show through the back of the sheet. */
        const val GHOST = 0.14f
        const val CAST_DARK = 0.35f
        const val CAST_WIDTH = 0.9f

        /** The darkest the roll is, at its crest, where it faces the light edge-on. */
        const val ROLL_DARK = 0.3f
        const val ROLL_STOPS = 9
        const val OPAQUE = 255
        const val MATRIX_VALUES = 9
        const val A = 0
        const val B = 1
        const val C = 2
        const val D = 3
        const val TX = 4
        const val TY = 5

        fun stop(i: Int) = i / (ROLL_STOPS - 1f)

        fun black(alpha: Float) = Color.argb((alpha.coerceIn(0f, 1f) * OPAQUE).toInt(), 0, 0, 0)
    }
}

package com.fabledsword.librarian.ui

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.addPathNodes
import androidx.compose.ui.unit.dp

/** One stroke of a glyph, or one filled shape. */
private class Part(
    val d: String,
    val filled: Boolean = false,
)

/**
 * The app's own icons, drawn here rather than taken from an icon library: the
 * web's Icon.svelte does the same, and the app draws only with what it ships. A
 * 24-unit square, stroked round at 1.75 like the web's, or filled where a shape
 * reads better solid (play, pause). Drawn in black and tinted by the Icon that
 * shows them, so a glyph follows its button.
 */
private fun glyph(
    name: String,
    vararg parts: Part,
): ImageVector =
    ImageVector
        .Builder(name, 24.dp, 24.dp, VIEW, VIEW)
        .apply {
            for (part in parts) {
                addPath(
                    pathData = addPathNodes(part.d),
                    fill = if (part.filled) SolidColor(Color.Black) else null,
                    stroke = if (part.filled) null else SolidColor(Color.Black),
                    strokeLineWidth = STROKE,
                    strokeLineCap = StrokeCap.Round,
                    strokeLineJoin = StrokeJoin.Round,
                )
            }
        }.build()

private const val VIEW = 24f
private const val STROKE = 1.75f

object Glyphs {
    val Play by lazy { glyph("play", Part("M7.5 4.5v15l12-7.5z", filled = true)) }
    val Pause by lazy { glyph("pause", Part("M6.5 4.5h4v15h-4zM13.5 4.5h4v15h-4z", filled = true)) }

    /** Back thirty seconds: an arrow turning back on itself. */
    val Rewind by lazy { glyph("rewind", Part("M4 12a8 8 0 1 0 2.4-5.7"), Part("M4 4v4.5h4.5")) }

    /** On thirty seconds. */
    val Forward by lazy { glyph("forward", Part("M20 12a8 8 0 1 1-2.4-5.7"), Part("M20 4v4.5h-4.5")) }

    /** The chapter before: a bar and a solid triangle pointing at it. */
    val Previous by lazy { glyph("previous", Part("M18 5.5v13L8.5 12z", filled = true), Part("M6 5.5v13")) }
    val Next by lazy { glyph("next", Part("M6 5.5v13l9.5-6.5z", filled = true), Part("M18 5.5v13")) }

    /** An open book: read, where a book is not played. */
    val Read by lazy {
        glyph(
            "read",
            Part("M12 6.5C9.5 4.8 6.5 4.5 3.5 5.5v13c3-1 6-.7 8.5 1"),
            Part("M12 6.5c2.5-1.7 5.5-2 8.5-1v13c-3-1-6-.7-8.5 1z"),
        )
    }

    /** How fast: a gauge with its needle. */
    val Speed by lazy { glyph("speed", Part("M5 18.5a8.5 8.5 0 1 1 14 0"), Part("M12 13.5l3.5-4")) }

    /** The sleep timer: a crescent moon. */
    val Sleep by lazy { glyph("sleep", Part("M19.5 14.5A8 8 0 0 1 9.5 4.5a8 8 0 1 0 10 10z")) }

    /** More: three dots, for what is seldom wanted. */
    val More by lazy { glyph("more", Part("M5 12h.01M12 12h.01M19 12h.01")) }

    /** Chapters, and any list of places: the web's "contents". */
    val Chapters by lazy { glyph("chapters", Part("M9 6h11M9 12h11M9 18h11M4.5 6h.01M4.5 12h.01M4.5 18h.01")) }
    val Back by lazy { glyph("back", Part("M15 5l-7 7 7 7")) }
    val Down by lazy { glyph("down", Part("M6 9l6 6 6-6")) }
    val Search by lazy { glyph("search", Part("M10.5 17a6.5 6.5 0 1 0 0-13 6.5 6.5 0 0 0 0 13zM15.5 15.5 20 20")) }
    val Person by lazy {
        glyph("person", Part("M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM4.5 20c.8-3.5 3.8-5.5 7.5-5.5s6.7 2 7.5 5.5"))
    }
    val Downloads by lazy { glyph("downloads", Part("M12 4v11M7.5 10.5 12 15l4.5-4.5M5 19.5h14")) }

    /** The Library: books standing on a shelf, one leaning. */
    val Library by lazy { glyph("library", Part("M5.5 4.5v15M10 4.5v15M14 5.5l4.5 13.5M4 19.5h16")) }

    /** A place marked in a recording: the ribbon, as the web's reader draws one. */
    val Bookmark by lazy { glyph("bookmark", Part("M7 4.5h10v15l-5-3.5-5 3.5z")) }

    /** Taking one thing out of a list. */
    val Remove by lazy { glyph("remove", Part("M6.5 6.5l11 11M17.5 6.5l-11 11")) }

    /** A loudspeaker sounding: how loud a speaker plays. */
    val Volume by lazy {
        glyph(
            "volume",
            Part("M4 9.5v5h3.5l4.5 4v-13l-4.5 4z"),
            Part("M15.5 9a4.2 4.2 0 0 1 0 6M18 6.5a7.8 7.8 0 0 1 0 11"),
        )
    }

    /** A speaker cabinet, its cone and its tweeter: where the book can be sent. */
    val Speaker by lazy {
        glyph(
            "speaker",
            Part("M7 3.5h10a1 1 0 0 1 1 1v15a1 1 0 0 1-1 1H7a1 1 0 0 1-1-1v-15a1 1 0 0 1 1-1z"),
            Part("M12 18a3 3 0 1 0 0-6 3 3 0 0 0 0 6z"),
            Part("M12 7.5h.01"),
        )
    }

    /** The phone itself, as a place to play. */
    val Phone by lazy {
        glyph(
            "phone",
            Part("M8.5 3.5h7a1 1 0 0 1 1 1v15a1 1 0 0 1-1 1h-7a1 1 0 0 1-1-1v-15a1 1 0 0 1 1-1z"),
            Part("M11 17.5h2"),
        )
    }

    /** The choice in use, in a list of places to play. */
    val Chosen by lazy {
        glyph("chosen", Part("M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z"), Part("M8.5 12.5l2.5 2.5 4.5-5"))
    }

    /** A choice not in use, beside [Chosen]. */
    val Unchosen by lazy { glyph("unchosen", Part("M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z")) }
}

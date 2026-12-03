package com.fabledsword.librarian.reader

import android.app.Activity
import android.content.Context
import android.content.ContextWrapper
import android.graphics.Bitmap
import android.graphics.Color
import android.graphics.Rect
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.view.PixelCopy
import android.webkit.WebView
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.LinearOutSlowInEasing
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.drawscope.drawIntoCanvas
import androidx.compose.ui.graphics.nativeCanvas
import androidx.core.view.drawToBitmap
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.coroutines.resume
import kotlin.math.abs

/**
 * One turn under way: the picture of the page it began on, and where the
 * finger has the page (edgeFor, in Way.kt, takes it from there).
 *
 * Followed, the page is drawn where the [finger] is, read straight from
 * the touch: no animation stands between them, since one restarted at
 * every move shows its first frame at where it last was and keeps the page
 * behind, lagging the finger.
 * [catchUp] blends, once, from where the page was held while the reader
 * turned beneath it to the finger. Settling, [x] and [y] carry it on.
 */
class Turn(
    val way: Way,
    val leaf: Leaf,
    val grab: Vec,
    /** The page the turn began on: the sheet turning on, the page uncovered turning back. */
    val picture: Bitmap,
    val paper: Int,
    start: Float,
    /** Two pages side by side, one of which turns; null for one page. [way] is then On, mirrored or not. */
    val spread: Spread? = null,
) {
    /** On a spread, the spread turned to, for the back of the turning page; null until pictured, or if it cannot be. */
    var back by mutableStateOf<Bitmap?>(null)

    private val begun = Vec(start, grab.y)
    var finger by mutableStateOf(begun)
    val catchUp = Animatable(0f)
    val x = Animatable(start)
    val y = Animatable(grab.y)

    /** Animated by [x] and [y] rather than following the finger. */
    var settling by mutableStateOf(false)

    /** Where the curl has the finger now. */
    fun at(): Vec = if (settling) Vec(x.value, y.value) else begun + (finger - begun) * catchUp.value

    /** The roll for where the finger is, at most [maxRadius] round; null lying flat. */
    fun curl(): Curl? {
        val at = at()
        // A spread's page lands flat on the other page.
        val round = if (spread == null) maxRadius else (maxRadius * landing(leaf, at.x)).coerceAtLeast(MIN_ROUND)
        return curlFor(grab, edgeFor(leaf, way, at, grab), round)
    }

    val maxRadius get() = leaf.width * RADIUS_SHARE
}

/**
 * The page curl: a turn that follows the finger, drawn over
 * the reader, with the real page beneath it.
 *
 * The page being left is pictured (PixelCopy: what is on the screen, which a
 * WebView's own software draw may not be) before anything covers it; then
 * the reader turns, still, under the picture, and only once it says the new
 * page is drawn — and the WebView that the frame showing it is up — does
 * the curl move off the picture. Turning on, the reader beneath the curl is
 * the live page. A turn that falls back turns the reader back the same way
 * before the picture is taken away.
 *
 * [stillTurn] turns the reader a page without its slide and returns once it
 * is on the screen; [slide] is the reader's own turn, for a device that asks
 * for no animation.
 */
class PageTurner(
    private val scope: CoroutineScope,
    private val view: () -> WebView?,
    private val stillTurn: suspend (dir: Int) -> Unit,
    private val slide: (dir: Int) -> Unit,
) : Drags {
    /** The turn being drawn; null when none is. */
    var turn by mutableStateOf<Turn?>(null)
        private set

    /** Where the reader's spine is while it shows two pages, as a share of its width; null for one (`spread`). */
    var spine: Float? = null

    private var busy = false
    private var shot: Bitmap? = null
    private var backShot: Bitmap? = null
    private var downX = 0f
    private var downY = 0f

    private var letGo: CompletableDeferred<Float>? = null

    override fun started(
        downX: Float,
        downY: Float,
        way: Way,
    ): Boolean {
        val web = view()
        if (web == null || busy || reducedMotion(web.context)) return false
        busy = true
        this.downX = downX
        this.downY = downY
        val release = CompletableDeferred<Float>().also { letGo = it }
        scope.launch { run(web, way, downY, release) }
        return true
    }

    override fun moved(
        x: Float,
        y: Float,
    ) {
        val t = turn ?: return
        val start = if (t.way == Way.On) flatX(t.leaf) else turnedX(t.leaf, t.way)
        val (low, high) = turnedX(t.leaf, t.way) to flatX(t.leaf)
        // A spread's page turning back is drawn as a turn on, mirrored.
        val across = if (t.spread?.mirrored == true) downX - x else x - downX
        t.finger = Vec((start + across).coerceIn(low, high), t.grab.y + y - downY)
    }

    override fun released(velocityX: Float) {
        letGo?.complete(velocityX)
    }

    /** A turn asked for without a drag — a tap at the page's edge, a key: the same curl, played. */
    fun asked(dir: Int) {
        val web = view() ?: return
        when {
            busy -> Unit
            reducedMotion(web.context) -> slide(dir)
            else -> {
                busy = true
                scope.launch { run(web, if (dir > 0) Way.On else Way.Back, web.height.toFloat(), release = null) }
            }
        }
    }

    private suspend fun run(
        web: WebView,
        way: Way,
        grabY: Float,
        release: CompletableDeferred<Float>?,
    ) {
        try {
            val spread = spreadOf(web, way)
            // A spread's turn back is a turn on, mirrored about the spine.
            val drawnAs = if (spread != null) Way.On else way
            val leaf = spread?.leaf(web.height.toFloat()) ?: Leaf(web.width.toFloat(), web.height.toFloat())
            val picture = capture(web) ?: return slide(if (way == Way.On) 1 else -1)
            val start = if (drawnAs == Way.On) flatX(leaf) else turnedX(leaf, drawnAs)
            val t = Turn(drawnAs, leaf, grabFor(leaf, grabY), picture, paperOf(picture), start, spread)
            t.settling = release == null
            turn = t
            // The picture is on the screen before the page beneath it changes.
            repeat(FRAMES_BEFORE_TURNING) { withFrameNanos { } }
            val dir = if (way == Way.On) 1 else -1
            stillTurn(dir)
            if (spread != null) t.back = rendered(web)
            val done = if (release == null) true else follow(t, release)
            settle(t, done, release == null)
            if (!done) stillTurn(-dir)
        } finally {
            turn = null
            letGo = null
            busy = false
        }
    }

    /** The curl after the finger until it lets go; whether the turn then completes. */
    private suspend fun follow(
        t: Turn,
        release: CompletableDeferred<Float>,
    ): Boolean {
        val catching = scope.launch { t.catchUp.animateTo(1f, tween(CATCH_UP_MS, easing = LinearOutSlowInEasing)) }
        val across = withTimeoutOrNull(HELD_AT_MOST_MS) { release.await() } ?: 0f
        val velocity = if (t.spread?.mirrored == true) -across else across
        catching.cancelAndJoin()
        val fling =
            view()
                ?.resources
                ?.displayMetrics
                ?.density
                ?.times(FLING_DP_PER_S) ?: Float.MAX_VALUE
        // By the finger, not by the page drawn under it, which may have
        // been held while the reader turned.
        return completes(t.way, t.leaf, t.finger.x, velocity, fling)
    }

    /** The page the rest of the way over, or back flat: by its own speed after a drag, in one stroke when asked. */
    private suspend fun settle(
        t: Turn,
        done: Boolean,
        played: Boolean,
    ) {
        val from = t.at()
        t.x.snapTo(from.x)
        t.y.snapTo(from.y)
        t.settling = true
        val end = if (done == (t.way == Way.On)) turnedX(t.leaf, t.way) else flatX(t.leaf)
        val share = abs(end - t.x.value) / (flatX(t.leaf) - turnedX(t.leaf, t.way))
        coroutineScope {
            // The corner's rise is edgeFor's, by how far over the page is.
            if (played) {
                launch { t.x.animateTo(end, tween(CURL_MS, easing = FastOutSlowInEasing)) }
            } else {
                val ms = (share * SETTLE_MS).toInt().coerceAtLeast(MIN_SETTLE_MS)
                launch { t.x.animateTo(end, tween(ms, easing = LinearOutSlowInEasing)) }
                launch { t.y.animateTo(t.grab.y, tween(ms, easing = LinearOutSlowInEasing)) }
            }
        }
    }

    /** Two pages side by side, by the reader's last `spread`, with the one [way] turns; null for one page. */
    private fun spreadOf(
        web: WebView,
        way: Way,
    ): Spread? {
        val width = web.width.toFloat()
        // A spine near an edge is not two pages a finger could turn.
        return spine
            ?.times(width)
            ?.takeIf { it >= width * MIN_PAGE_SHARE && it <= width * (1f - MIN_PAGE_SHARE) }
            ?.let { Spread(it, width, mirrored = way == Way.Back) }
    }

    /**
     * The WebView's own drawing of what it shows now, for the back of a
     * spread's turning page; null if it cannot be had. Not a PixelCopy: the
     * screen there is the picture covering the WebView.
     */
    private fun rendered(web: WebView): Bitmap? {
        if (web.width <= 0 || web.height <= 0) return null
        val bitmap =
            backShot?.takeIf { it.width == web.width && it.height == web.height }
                ?: Bitmap.createBitmap(web.width, web.height, Bitmap.Config.ARGB_8888).also { backShot = it }
        return runCatching {
            bitmap.eraseColor(Color.TRANSPARENT)
            val canvas = android.graphics.Canvas(bitmap)
            canvas.translate(-web.scrollX.toFloat(), -web.scrollY.toFloat())
            web.draw(canvas)
            bitmap
        }.getOrNull()
    }

    /** What is on the screen where [web] is, into a bitmap kept between turns; null if it cannot be had. */
    private suspend fun capture(web: WebView): Bitmap? {
        if (web.width <= 0 || web.height <= 0) return null
        val bitmap =
            shot?.takeIf { it.width == web.width && it.height == web.height }
                ?: Bitmap.createBitmap(web.width, web.height, Bitmap.Config.ARGB_8888).also { shot = it }
        val window = web.context.activity()?.window
        val at = IntArray(2).also(web::getLocationInWindow)
        val copied =
            window?.let {
                withTimeoutOrNull(CAPTURE_WITHIN_MS) {
                    suspendCancellableCoroutine { done ->
                        PixelCopy.request(
                            it,
                            Rect(at[0], at[1], at[0] + web.width, at[1] + web.height),
                            bitmap,
                            { result -> if (done.isActive) done.resume(result) },
                            Handler(Looper.getMainLooper()),
                        )
                    }
                }
            }
        // The WebView's own drawing is the second best: it may differ from the screen.
        return if (copied == PixelCopy.SUCCESS) bitmap else runCatching { web.drawToBitmap() }.getOrNull()
    }
}

/** The turn being drawn over the reader. */
@Composable
fun TurnOverlay(
    turn: Turn,
    modifier: Modifier = Modifier,
) {
    val drawer = remember { PageTurn() }
    Canvas(modifier) {
        val curl = turn.curl()
        val spread = turn.spread
        drawIntoCanvas {
            if (spread != null) {
                drawer.drawSpread(
                    canvas = it.nativeCanvas,
                    spread = spread,
                    leaf = turn.leaf,
                    curl = curl,
                    sheet = turn.picture,
                    back = turn.back,
                    paper = turn.paper,
                    maxRadius = turn.maxRadius,
                )
            } else {
                drawer.draw(
                    canvas = it.nativeCanvas,
                    leaf = turn.leaf,
                    curl = curl,
                    sheet = turn.picture.takeIf { turn.way == Way.On },
                    under = turn.picture.takeIf { turn.way == Way.Back },
                    way = turn.way,
                    paper = turn.paper,
                    maxRadius = turn.maxRadius,
                )
            }
        }
    }
}

/** Returns once [web] has drawn a frame of what its page now shows (the DOM, not just the script, is on the screen). */
suspend fun visualState(web: WebView) {
    withTimeoutOrNull(VISUAL_WITHIN_MS) {
        suspendCancellableCoroutine { done ->
            web.postVisualStateCallback(
                0L,
                object : WebView.VisualStateCallback() {
                    override fun onComplete(requestId: Long) {
                        if (done.isActive) done.resume(Unit)
                    }
                },
            )
        }
    }
}

/** The page's own colour: its margin, at the left edge halfway down, clear of the words and the bars. */
private fun paperOf(picture: Bitmap): Int =
    picture.getPixel(
        PAPER_INSET.coerceAtMost(picture.width - 1),
        picture.height / 2,
    )

private tailrec fun Context.activity(): Activity? =
    when (this) {
        is Activity -> this
        is ContextWrapper -> baseContext.activity()
        else -> null
    }

/** The device asks for no animation: the curl is skipped and the reader keeps its slide. */
fun reducedMotion(context: Context): Boolean =
    Settings.Global.getFloat(context.contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f) == 0f

/** The least a spread's roll is round as it lands, in px: a roll of none has no shade to draw. */
private const val MIN_ROUND = 1f

/** Of the reader's width, the least either page of a spread is for the turn to be one page's. */
private const val MIN_PAGE_SHARE = 0.25f

/** How round the roll is at most, as a share of the page's width. Much below this the roll reads as a fold. */
private const val RADIUS_SHARE = 0.2f

/** How long the page takes to come from where it was held to under the finger, once the reader has turned. */
private const val CATCH_UP_MS = 120

/** How fast across a let-go must be to decide the turn by itself, whatever the distance. */
private const val FLING_DP_PER_S = 700f

/** A turn played for a tap or a key: slow enough to be seen as a page turning, not a flash. */
private const val CURL_MS = 650
private const val SETTLE_MS = 360
private const val MIN_SETTLE_MS = 90

private const val PAPER_INSET = 2
private const val FRAMES_BEFORE_TURNING = 2
private const val CAPTURE_WITHIN_MS = 1_000L
private const val VISUAL_WITHIN_MS = 1_000L

/** A finger held on the page longer than this is taken to have let go where it is. */
private const val HELD_AT_MOST_MS = 120_000L

package com.fabledsword.librarian.reader

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.graphics.Rect
import android.view.ActionMode
import android.view.Menu
import android.view.MenuItem
import android.view.MotionEvent
import android.view.VelocityTracker
import android.view.View
import android.view.ViewConfiguration
import android.webkit.WebView
import kotlin.math.abs

/**
 * The reader's WebView, without the system's Copy / Share / Select all menu
 * over selected text. The reader has its own bar for a selection, with
 * Copy in it, and the two menus at once were one action offered twice.
 * The selection itself is kept: the WebView's own callback
 * still runs, and only its menu is emptied, which leaves the floating
 * toolbar nothing to show.
 *
 * It also hands a sideways drag across the page to the app's page curl,
 * while the reader allows it ([drags]). Decided here, in
 * its own dispatch, rather than by a parent intercepting: the page claims
 * its touches, and Chromium then forbids a parent to intercept them. A drag
 * is taken once it has gone past the touch slop more across than down; the
 * page is told its touch was cancelled. A tap never is taken.
 */
class QuietWebView(
    context: Context,
) : WebView(context) {
    /** Who takes a drag across the page; null while the reader wants every touch itself. */
    var drags: Drags? = null

    private val slop = ViewConfiguration.get(context).scaledTouchSlop
    private var downX = 0f
    private var downY = 0f
    private var taking = false
    private var velocity: VelocityTracker? = null

    override fun dispatchTouchEvent(event: MotionEvent): Boolean {
        if (event.actionMasked == MotionEvent.ACTION_DOWN) {
            downX = event.x
            downY = event.y
            taking = false
            velocity?.recycle()
            velocity = VelocityTracker.obtain()
        }
        velocity?.addMovement(event)
        if (!taking && event.actionMasked == MotionEvent.ACTION_MOVE && takes(event)) {
            taking = true
            val cancel = MotionEvent.obtain(event).apply { action = MotionEvent.ACTION_CANCEL }
            super.dispatchTouchEvent(cancel)
            cancel.recycle()
        }
        if (!taking) return super.dispatchTouchEvent(event)
        val to = drags
        when (event.actionMasked) {
            MotionEvent.ACTION_MOVE -> to?.moved(event.x, event.y)
            MotionEvent.ACTION_UP -> {
                velocity?.computeCurrentVelocity(PER_SECOND)
                to?.released(velocity?.xVelocity ?: 0f)
                taking = false
            }
            MotionEvent.ACTION_CANCEL -> {
                to?.released(0f)
                taking = false
            }
        }
        return true
    }

    /** Whether this move makes the touch a drag across the page the app takes. */
    private fun takes(event: MotionEvent): Boolean {
        val dx = event.x - downX
        val dy = event.y - downY
        if (event.pointerCount != 1 || abs(dx) <= slop || abs(dx) <= abs(dy)) return false
        return drags?.started(downX, downY, if (dx < 0) Way.On else Way.Back) == true
    }

    override fun onDetachedFromWindow() {
        velocity?.recycle()
        velocity = null
        super.onDetachedFromWindow()
    }

    override fun startActionMode(
        callback: ActionMode.Callback?,
        type: Int,
    ): ActionMode? = super.startActionMode(callback?.let(::NoMenu), type)

    override fun startActionMode(callback: ActionMode.Callback?): ActionMode? =
        super.startActionMode(callback?.let(::NoMenu))
}

/** What the page curl is told of a drag the app has taken, in the WebView's own coordinates. */
interface Drags {
    /**
     * A drag across the page began where the finger went down, turning it
     * [way]; false declines it, and the page keeps it.
     */
    fun started(
        downX: Float,
        downY: Float,
        way: Way,
    ): Boolean

    fun moved(
        x: Float,
        y: Float,
    )

    /** Let go, moving across at [velocityX] pixels a second (0 when the touch was cancelled). */
    fun released(velocityX: Float)
}

private const val PER_SECOND = 1000

/** [inner] as it was, with its menu items taken away as soon as it adds them. */
private class NoMenu(
    private val inner: ActionMode.Callback,
) : ActionMode.Callback2() {
    override fun onCreateActionMode(
        mode: ActionMode,
        menu: Menu,
    ): Boolean {
        inner.onCreateActionMode(mode, menu)
        menu.clear()
        return true
    }

    override fun onPrepareActionMode(
        mode: ActionMode,
        menu: Menu,
    ): Boolean {
        inner.onPrepareActionMode(mode, menu)
        menu.clear()
        return true
    }

    override fun onActionItemClicked(
        mode: ActionMode,
        item: MenuItem,
    ): Boolean = inner.onActionItemClicked(mode, item)

    override fun onDestroyActionMode(mode: ActionMode) = inner.onDestroyActionMode(mode)

    override fun onGetContentRect(
        mode: ActionMode,
        view: View,
        outRect: Rect,
    ) {
        if (inner is ActionMode.Callback2) {
            inner.onGetContentRect(mode, view, outRect)
        } else {
            super.onGetContentRect(mode, view, outRect)
        }
    }
}

/** The reader's Copy: onto the system clipboard, which the page itself may be refused. */
fun copyToClipboard(
    context: Context,
    text: String,
) {
    context.getSystemService(ClipboardManager::class.java)?.setPrimaryClip(ClipData.newPlainText("From the book", text))
}

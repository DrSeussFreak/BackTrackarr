package com.drseussfreak.backtrackarr

import android.content.Context
import android.content.res.ColorStateList
import android.view.Gravity
import android.view.MotionEvent
import android.view.View
import android.view.ViewConfiguration
import android.view.ViewGroup
import android.widget.FrameLayout
import android.widget.ProgressBar
import kotlin.math.min

/**
 * Pull down to refresh, like other Android apps: drag down from the top of a
 * page and let go once the circle is fully down. The app is built without
 * the support libraries, so this is a small one of its own.
 *
 * [onRefresh] gets a `done` to call when the page has loaded again.
 */
class PullRefresh(c: Context, private val ui: Ui, private val onRefresh: (done: () -> Unit) -> Unit) : FrameLayout(c) {
    private val slop = ViewConfiguration.get(c).scaledTouchSlop
    private val size = ui.dp(40)
    private val trigger = ui.dp(76).toFloat()
    private val furthest = ui.dp(110).toFloat()
    private var downY = 0f
    private var pulling = false
    private var refreshing = false

    private val circle = FrameLayout(c).apply {
        background = ui.rounded(C.PANEL, 99, C.LINE)
        elevation = ui.dp(4).toFloat()
        addView(ProgressBar(c).apply {
            indeterminateTintList = ColorStateList.valueOf(C.ACCENT)
        }, LayoutParams(ui.dp(26), ui.dp(26), Gravity.CENTER))
        contentDescription = "Refreshing"
        visibility = View.INVISIBLE
    }

    /** The page inside; the circle stays on top of it. */
    fun setContent(v: View) {
        removeAllViews()
        addView(v, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
        addView(circle, LayoutParams(size, size, Gravity.TOP or Gravity.CENTER_HORIZONTAL))
        park()
    }

    private fun park() {
        circle.translationY = -size.toFloat()
        circle.alpha = 0f
        circle.visibility = View.INVISIBLE
    }

    /** True when something inside can still scroll up, so a drag scrolls it instead. */
    // Pages put their scrolling view within a few levels of the top; looking
    // no deeper keeps long lists quick to check on every move.
    private fun canScrollUp(v: View?, depth: Int = 0): Boolean {
        if (v == null || v === circle || v.visibility != View.VISIBLE || depth > 4) return false
        if (v.canScrollVertically(-1)) return true
        if (v is ViewGroup) for (i in 0 until v.childCount) if (canScrollUp(v.getChildAt(i), depth + 1)) return true
        return false
    }

    override fun onInterceptTouchEvent(e: MotionEvent): Boolean {
        if (refreshing || !isEnabled) return false
        when (e.actionMasked) {
            MotionEvent.ACTION_DOWN -> { downY = e.y; pulling = false }
            MotionEvent.ACTION_MOVE -> {
                val dy = e.y - downY
                if (!pulling && dy > slop && !canScrollUp(getChildAt(0))) {
                    pulling = true
                    downY = e.y
                    circle.visibility = View.VISIBLE
                }
            }
        }
        return pulling
    }

    override fun onTouchEvent(e: MotionEvent): Boolean {
        if (!pulling) return super.onTouchEvent(e)
        when (e.actionMasked) {
            MotionEvent.ACTION_MOVE -> {
                val pull = min((e.y - downY) * 0.5f, furthest).coerceAtLeast(0f)
                circle.translationY = pull - size
                circle.alpha = min(1f, pull / trigger)
                circle.rotation = pull * 2
            }
            MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> {
                pulling = false
                val pull = circle.translationY + size
                if (e.actionMasked == MotionEvent.ACTION_UP && pull >= trigger) start() else hide()
            }
        }
        return true
    }

    private fun start() {
        refreshing = true
        circle.animate().translationY(trigger - size).alpha(1f).setDuration(150).start()
        onRefresh { post { finish() } }
    }

    private fun finish() {
        refreshing = false
        hide()
    }

    private fun hide() {
        circle.animate().translationY(-size.toFloat()).alpha(0f).setDuration(200)
            .withEndAction { if (!refreshing && !pulling) circle.visibility = View.INVISIBLE }.start()
    }
}

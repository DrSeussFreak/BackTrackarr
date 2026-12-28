package com.drseussfreak.backtrackarr

import android.app.Dialog
import android.graphics.Color
import android.graphics.drawable.ColorDrawable
import android.os.SystemClock
import android.view.Gravity
import android.view.View
import android.view.WindowManager
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.ScrollView

/**
 * The "What's new" card shown once after the app is updated.
 *
 * For every release: add an entry at the top whose version is versionName in
 * AndroidManifest.xml (build.sh stops if they differ), in plain words, most
 * useful first. Someone who skipped a few updates sees each one they missed.
 */
object WhatsNew {
    class Release(val version: String, vararg val items: String)

    private val releases = listOf(
        Release("2.11.2",
            "Searching and filtering works again in Auto-delete, and on the other Admin pages with a search",
            "The keyboard's Search key starts the search"),
        Release("2.11.1",
            "Parts of a page you opened, such as those in Settings and Notifications, stay open after you save",
            "Notices are about BackTrackarr itself, with Discord as one more place they can go"),
        Release("2.11.0",
            "Admin now has every page the website has: App updates, People, Downloads, Requests, Frontarr and the Notification center"),
        Release("2.10.0",
            "This card, so you can see what changed after each update",
            "Admin → What's new shows it again, with earlier updates"),
        Release("2.9.0",
            "A Requests tab: ask for a movie, a show, a download or more access, and see the answer",
            "Ask for this, on movie, episode and show pages",
            "Approve or turn down requests here, if you answer them",
            "An optional phone notice when your request is answered"),
        Release("2.8.0",
            "Tap a notice on your phone to open its page, where you can mute, pause or dismiss it",
            "Silent notices arrive without a sound"),
        Release("2.7.0",
            "BackTrackarr's notices on your phone, if you switch them on",
            "Auto-delete choices on a show's or movie's own page",
            "The name you chose for each person, everywhere"))

    private const val SEEN = "seen_release"
    private var open: Dialog? = null

    private fun seen(app: MainActivity) = Api.prefs(app).edit().putString(SEEN, releases[0].version).apply()

    /** The updates this phone hasn't been told about; none on a new install. */
    private fun missed(app: MainActivity): List<Release> {
        val last = Api.prefs(app).getString(SEEN, null)
        if (last == null) {
            // Apps before 2.10.0 never saved this, but Android knows whether it was updated.
            val updated = try {
                app.packageManager.getPackageInfo(app.packageName, 0).run { lastUpdateTime != firstInstallTime }
            } catch (e: Exception) { false }
            if (updated) return releases.take(1)
            seen(app)
            return emptyList()
        }
        val n = releases.indexOfFirst { it.version == last }
        return releases.take(if (n < 0) 1 else n)
    }

    /** After an update: the card, then [then]. Otherwise just [then]. */
    fun afterUpdate(app: MainActivity, then: () -> Unit) {
        if (open != null) return
        val news = missed(app)
        if (news.isEmpty()) then() else show(app, news) {
            seen(app)
            then()
        }
    }

    /** From Admin: every update listed here. */
    fun showAll(app: MainActivity) {
        if (open == null) show(app, releases) { }
    }

    /** The screen is going away. A card nobody closed shows again. */
    fun drop() {
        open?.setOnDismissListener(null)
        open?.dismiss()
        open = null
    }

    private fun show(app: MainActivity, list: List<Release>, done: () -> Unit) {
        val ui = app.ui
        val dialog = Dialog(app)
        val openedAt = SystemClock.uptimeMillis()
        // A tap meant for the page underneath must not close the card before it is seen.
        val close = View.OnClickListener { if (SystemClock.uptimeMillis() - openedAt > 350) dialog.dismiss() }

        val lines = ui.vbox().apply { setOnClickListener(close) }
        list.forEachIndexed { i, r ->
            if (list.size > 1) lines.addView(ui.text("Update ${r.version}", 14f, C.MUTED, true).apply {
                setPadding(0, ui.dp(if (i == 0) 0 else 14), 0, ui.dp(2))
                if (android.os.Build.VERSION.SDK_INT >= 28) isAccessibilityHeading = true
            })
            for (item in r.items) {
                val row = ui.hbox().apply {
                    gravity = Gravity.TOP
                    setPadding(0, ui.dp(5), 0, ui.dp(5))
                }
                row.addView(View(app).apply { background = ui.rounded(C.ACCENT, 99) },
                    LinearLayout.LayoutParams(ui.dp(8), ui.dp(8)).apply { topMargin = ui.dp(7); marginEnd = ui.dp(12) })
                row.addView(ui.text(item, 16f), LinearLayout.LayoutParams(0, WRAP, 1f))
                lines.addView(row)
            }
        }

        val card = ui.vbox().apply {
            background = ui.rounded(C.PANEL, 18, C.LINE)
            setPadding(ui.dp(20), ui.dp(20), ui.dp(20), ui.dp(20))
            setOnClickListener(close)
            if (list.size == 1) addView(ui.text("Update ${list[0].version}", 14f, C.MUTED, true))
            addView(ui.text("What's new", 24f, C.INK, true).apply {
                letterSpacing = -0.01f
                if (android.os.Build.VERSION.SDK_INT >= 28) isAccessibilityHeading = true
            })
            // Weighted, so a long list scrolls and the button stays on screen.
            addView(ScrollView(app).apply { addView(lines) },
                LinearLayout.LayoutParams(MATCH, WRAP, 1f).apply { topMargin = ui.dp(10); bottomMargin = ui.dp(16) })
            addView(ui.button("Got it") { dialog.dismiss() }, LinearLayout.LayoutParams(MATCH, ui.dp(48)))
        }

        dialog.setTitle("What's new")
        dialog.setContentView(FrameLayout(app).apply { addView(card, FrameLayout.LayoutParams(MATCH, WRAP)) })
        dialog.setCanceledOnTouchOutside(true)
        dialog.setOnDismissListener {
            open = null
            done()
        }
        dialog.window?.apply {
            setBackgroundDrawable(ColorDrawable(Color.TRANSPARENT))
            addFlags(WindowManager.LayoutParams.FLAG_DIM_BEHIND)
            setDimAmount(0.7f)
            setLayout(minOf(app.resources.displayMetrics.widthPixels - ui.dp(32), ui.dp(460)), WRAP)
        }
        open = dialog
        dialog.show()
    }
}

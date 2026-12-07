package com.drseussfreak.backtrackarr

import android.content.Context
import android.content.res.ColorStateList
import android.graphics.Typeface
import android.graphics.drawable.ColorDrawable
import android.graphics.drawable.Drawable
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.RippleDrawable
import android.text.TextUtils
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.FrameLayout
import android.widget.HorizontalScrollView
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.ScrollView
import android.widget.TextView
import org.json.JSONObject
import java.text.NumberFormat
import java.text.SimpleDateFormat
import java.util.Calendar
import java.util.Date
import java.util.Locale

/** The site's dark colours. */
object C {
    const val BG = 0xFF111110.toInt()
    const val BAR = 0xFF0A0A09.toInt()
    const val PANEL = 0xFF1D1D1B.toInt()
    const val PANEL2 = 0xFF262624.toInt()
    const val INK = 0xFFECEBE6.toInt()
    const val MUTED = 0xFF9A9A93.toInt()
    const val LINE = 0xFF2E2E2B.toInt()
    const val ACCENT = 0xFFFB923C.toInt()
    const val ACCENT_INK = 0xFF1C1C1A.toInt()
    const val OK = 0xFF4ADE80.toInt()
    const val WARN = 0xFFFBBF24.toInt()
    const val BAD = 0xFFF87171.toInt()
    const val MOVIE = 0xFFA78BFA.toInt()
    const val EPISODE = 0xFF38BDF8.toInt()
}

const val MATCH = ViewGroup.LayoutParams.MATCH_PARENT
const val WRAP = ViewGroup.LayoutParams.WRAP_CONTENT

/** Builds the app's views in code: big touch targets, one look everywhere. */
class Ui(val c: Context) {
    private val density = c.resources.displayMetrics.density

    fun dp(v: Int): Int = (v * density + 0.5f).toInt()

    fun rounded(color: Int, radius: Int = 14, stroke: Int = 0): GradientDrawable = GradientDrawable().apply {
        setColor(color)
        cornerRadius = dp(radius).toFloat()
        if (stroke != 0) setStroke(dp(1), stroke)
    }

    /** A background that shows a touch. */
    fun pressable(base: Drawable?, radius: Int = 14): Drawable =
        RippleDrawable(ColorStateList.valueOf(0x33FFFFFF), base, base ?: rounded(0xFFFFFFFF.toInt(), radius))

    fun text(s: CharSequence, size: Float = 16f, color: Int = C.INK, bold: Boolean = false): TextView = TextView(c).apply {
        text = s
        textSize = size
        setTextColor(color)
        if (bold) typeface = Typeface.DEFAULT_BOLD
        setLineSpacing(dp(2).toFloat(), 1f)
    }

    fun heading(s: String): TextView = text(s.uppercase(Locale.getDefault()), 13f, C.MUTED, true).apply {
        letterSpacing = 0.06f
        setPadding(dp(4), dp(22), dp(4), dp(8))
    }

    fun button(label: String, primary: Boolean = true, onClick: () -> Unit): TextView = text(label, 16f, if (primary) C.ACCENT_INK else C.ACCENT, true).apply {
        gravity = Gravity.CENTER
        minHeight = dp(54)
        setPadding(dp(18), dp(10), dp(18), dp(10))
        background = pressable(if (primary) rounded(C.ACCENT) else rounded(0, stroke = C.ACCENT))
        isClickable = true
        isFocusable = true
        setOnClickListener { onClick() }
    }

    fun vbox(): LinearLayout = LinearLayout(c).apply { orientation = LinearLayout.VERTICAL }

    fun hbox(): LinearLayout = LinearLayout(c).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
    }

    fun card(): LinearLayout = vbox().apply {
        background = rounded(C.PANEL, 16)
        setPadding(dp(16), dp(10), dp(16), dp(10))
    }

    /** A page: scrolls, with room at the sides. */
    fun page(): Pair<ScrollView, LinearLayout> {
        val inner = vbox().apply { setPadding(dp(14), dp(6), dp(14), dp(28)) }
        val scroll = ScrollView(c).apply {
            isFillViewport = true
            addView(inner, FrameLayout.LayoutParams(MATCH, WRAP))
        }
        return scroll to inner
    }

    fun gap(parent: LinearLayout, h: Int = 10) {
        parent.addView(View(c), LinearLayout.LayoutParams(1, dp(h)))
    }

    fun add(parent: LinearLayout, child: View, top: Int = 0) {
        parent.addView(child, LinearLayout.LayoutParams(MATCH, WRAP).apply { topMargin = dp(top) })
    }

    /** A row to tap: a title, up to two lines under it, and an optional note at the right. */
    fun row(title: CharSequence, sub: CharSequence? = null, note: CharSequence? = null, noteColor: Int = C.ACCENT,
            onClick: (() -> Unit)? = null): LinearLayout {
        val row = hbox().apply {
            minimumHeight = dp(64)
            setPadding(dp(4), dp(10), dp(4), dp(10))
        }
        val texts = vbox()
        texts.addView(text(title, 16f, C.INK, true).apply {
            maxLines = 2
            ellipsize = TextUtils.TruncateAt.END
        })
        if (!sub.isNullOrEmpty()) texts.addView(text(sub, 14f, C.MUTED).apply {
            maxLines = 3
            ellipsize = TextUtils.TruncateAt.END
        })
        row.addView(texts, LinearLayout.LayoutParams(0, WRAP, 1f))
        if (!note.isNullOrEmpty()) row.addView(text(note, 14f, noteColor, true).apply {
            setPadding(dp(10), 0, 0, 0)
            gravity = Gravity.END
        })
        if (onClick != null) {
            row.addView(text("›", 26f, C.MUTED).apply { setPadding(dp(10), 0, dp(2), dp(3)) })
            row.background = pressable(ColorDrawable(0), 10)
            row.isClickable = true
            row.setOnClickListener { onClick() }
        }
        return row
    }

    /** A card holding rows with thin lines between them. */
    fun list(rows: List<View>): LinearLayout {
        val box = card().apply { setPadding(dp(12), dp(2), dp(12), dp(2)) }
        rows.forEachIndexed { i, r ->
            if (i > 0) box.addView(View(c).apply { setBackgroundColor(C.LINE) }, LinearLayout.LayoutParams(MATCH, 1))
            box.addView(r, LinearLayout.LayoutParams(MATCH, WRAP))
        }
        return box
    }

    fun spinner(): View = FrameLayout(c).apply {
        addView(ProgressBar(c).apply { indeterminateTintList = ColorStateList.valueOf(C.ACCENT) },
            FrameLayout.LayoutParams(dp(48), dp(48), Gravity.CENTER))
    }

    fun tag(s: String, color: Int): TextView = text(s, 12f, color, true).apply {
        background = rounded(0, 8, color)
        setPadding(dp(8), dp(2), dp(8), dp(3))
    }

    /** Choices in a row; the picked one is filled. */
    fun chips(options: List<Pair<String, String>>, selected: String, onPick: (String) -> Unit): View {
        val box = hbox().apply { setPadding(0, dp(4), 0, dp(4)) }
        for ((value, label) in options) {
            val on = value == selected
            box.addView(text(label, 15f, if (on) C.ACCENT_INK else C.INK, true).apply {
                gravity = Gravity.CENTER
                minHeight = dp(44)
                minWidth = dp(72)
                setPadding(dp(16), dp(6), dp(16), dp(6))
                background = pressable(if (on) rounded(C.ACCENT, 22) else rounded(C.PANEL2, 22), 22)
                isClickable = true
                setOnClickListener { if (!on) onPick(value) }
            }, LinearLayout.LayoutParams(WRAP, WRAP).apply { marginEnd = dp(8) })
        }
        return HorizontalScrollView(c).apply {
            isHorizontalScrollBarEnabled = false
            addView(box)
        }
    }

    fun icon(res: Int, color: Int, sizeDp: Int = 24): ImageView = ImageView(c).apply {
        val d = c.getDrawable(res)!!.mutate()
        d.setTint(color)
        setImageDrawable(d)
        layoutParams = LinearLayout.LayoutParams(dp(sizeDp), dp(sizeDp))
    }

    /** A plain message, with buttons under it. */
    fun message(title: String, body: String?, vararg buttons: Pair<String, () -> Unit>): View {
        val box = vbox().apply {
            gravity = Gravity.CENTER
            setPadding(dp(28), dp(28), dp(28), dp(28))
        }
        box.addView(text(title, 22f, C.INK, true).apply { gravity = Gravity.CENTER })
        if (!body.isNullOrEmpty()) box.addView(text(body, 16f, C.MUTED).apply {
            gravity = Gravity.CENTER
            setPadding(0, dp(10), 0, dp(10))
        })
        buttons.forEachIndexed { i, (label, go) ->
            box.addView(button(label, i == 0, go), LinearLayout.LayoutParams(MATCH, WRAP).apply { topMargin = dp(12) })
        }
        return ScrollView(c).apply {
            isFillViewport = true
            addView(box, FrameLayout.LayoutParams(MATCH, WRAP))
        }
    }
}

/** Numbers, dates and titles as the site writes them. */
object Fmt {
    fun num(n: Long): String = NumberFormat.getIntegerInstance().format(n)

    fun ep(season: Int, episode: Int): String = String.format(Locale.US, "S%02dE%02d", season, episode)

    fun hours(seconds: Long): String {
        val h = seconds / 3600
        return if (h >= 48) num(h) + " h" else "${h}h ${(seconds % 3600) / 60}m"
    }

    private fun sameDay(a: Calendar, b: Calendar) =
        a.get(Calendar.YEAR) == b.get(Calendar.YEAR) && a.get(Calendar.DAY_OF_YEAR) == b.get(Calendar.DAY_OF_YEAR)

    /** "Today", "Yesterday", "Mon 5 Dec" or "Mon 5 Dec 2024". */
    fun day(unix: Long): String {
        if (unix <= 0) return ""
        val at = Calendar.getInstance().apply { timeInMillis = unix * 1000 }
        val now = Calendar.getInstance()
        if (sameDay(at, now)) return "Today"
        now.add(Calendar.DAY_OF_YEAR, -1)
        if (sameDay(at, now)) return "Yesterday"
        now.add(Calendar.DAY_OF_YEAR, 2)
        if (sameDay(at, now)) return "Tomorrow"
        val pattern = if (at.get(Calendar.YEAR) == now.get(Calendar.YEAR)) "EEE d MMM" else "EEE d MMM yyyy"
        return SimpleDateFormat(pattern, Locale.getDefault()).format(Date(unix * 1000))
    }

    fun time(unix: Long): String = SimpleDateFormat("HH:mm", Locale.getDefault()).format(Date(unix * 1000))

    fun whenText(unix: Long): String = if (unix <= 0) "" else day(unix) + " " + time(unix)

    /** The big line for a play: the show for an episode, else the title. */
    fun mediaMain(m: JSONObject): String {
        val show = m.optString("show_title")
        return when (m.optString("kind")) {
            "episode" -> show.ifEmpty { m.optString("title") }
            "track" -> m.optString("title")
            else -> m.optString("title") + if (m.optInt("year") > 0) " (" + m.optInt("year") + ")" else ""
        }
    }

    /** The line under it: the episode, or the artist and album. */
    fun mediaSub(m: JSONObject): String = when (m.optString("kind")) {
        "episode" -> ep(m.optInt("season"), m.optInt("episode")) + (m.optString("title").let { if (it.isEmpty()) "" else " · $it" })
        "track" -> listOf(m.optString("show_title"), m.optString("album")).filter { it.isNotEmpty() }.joinToString(" · ")
        "movie" -> "Movie"
        else -> m.optString("kind").replaceFirstChar { it.uppercase() }
    }

    fun season(n: Int): String = if (n == 0) "Specials" else "Season $n"

    fun plural(n: Int, one: String, many: String = one + "s"): String = "$n " + if (n == 1) one else many
}

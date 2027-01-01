package com.drseussfreak.backtrackarr

import android.content.Context
import android.content.res.ColorStateList
import android.content.res.Configuration
import android.graphics.Outline
import android.graphics.RenderEffect
import android.graphics.Shader
import android.graphics.Typeface
import android.graphics.drawable.ColorDrawable
import android.graphics.drawable.Drawable
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.RippleDrawable
import android.os.Build
import android.text.Spannable
import android.text.SpannableString
import android.text.Spanned
import android.text.TextPaint
import android.text.TextUtils
import android.text.style.ClickableSpan
import android.view.MotionEvent
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.ViewOutlineProvider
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

/**
 * The site's colours (internal/web/static/app.css), light or dark to match
 * the phone, as the site follows the browser.
 */
/** A name inside a line that opens its page when tapped, like a link on the site. */
class TapSpan(val go: () -> Unit) : ClickableSpan() {
    override fun onClick(widget: View) = go()
    override fun updateDrawState(ds: TextPaint) {
        ds.color = C.ACCENT
        ds.isUnderlineText = false
    }
}

/** [s] as a link that runs [go] when tapped. Join pieces with [TextUtils.concat]. */
fun link(s: String, go: () -> Unit): CharSequence =
    SpannableString(s).apply { setSpan(TapSpan(go), 0, s.length, Spannable.SPAN_EXCLUSIVE_EXCLUSIVE) }

/**
 * Lets the [link]s in a text be tapped while a tap anywhere else still
 * reaches the row around it.
 */
@android.annotation.SuppressLint("ClickableViewAccessibility")
fun tapLinks(tv: TextView) {
    val sp = tv.text as? Spanned ?: return
    if (sp.getSpans(0, sp.length, TapSpan::class.java).isEmpty()) return
    tv.setOnTouchListener { v, e ->
        val t = v as TextView
        val layout = t.layout ?: return@setOnTouchListener false
        val x = e.x - t.totalPaddingLeft + t.scrollX
        val y = e.y.toInt() - t.totalPaddingTop + t.scrollY
        val line = layout.getLineForVertical(y)
        if (x < layout.getLineLeft(line) || x > layout.getLineRight(line)) return@setOnTouchListener false
        val off = layout.getOffsetForHorizontal(line, x)
        val hit = (t.text as? Spanned)?.getSpans(off, off, TapSpan::class.java)?.firstOrNull() ?: return@setOnTouchListener false
        if (e.action == MotionEvent.ACTION_UP) hit.go()
        true
    }
}

object C {
    var dark = true

    /** Picks light or dark from the phone's setting. */
    fun use(c: Context) {
        dark = (c.resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES
    }

    private fun pick(light: Long, night: Long): Int = (if (dark) night else light).toInt()

    val BG: Int get() = pick(0xFFF6F6F4, 0xFF161615)
    val PANEL: Int get() = pick(0xFFFFFFFF, 0xFF222220)
    val PANEL2: Int get() = pick(0xFFFBFBFA, 0xFF2A2A27)
    val BAR: Int get() = PANEL
    val INK: Int get() = pick(0xFF1C1C1A, 0xFFEFEEE9)
    val MUTED: Int get() = pick(0xFF62625D, 0xFFA8A8A0)
    val LINE: Int get() = pick(0xFFE4E3DF, 0xFF36362F)
    val ACCENT: Int get() = pick(0xFFC2410C, 0xFFFB923C)
    val ACCENT_INK: Int get() = pick(0xFFFFFFFF, 0xFF1C1C1A)
    val OK: Int get() = pick(0xFF15803D, 0xFF4ADE80)
    val WARN: Int get() = pick(0xFFB45309, 0xFFFBBF24)
    val BAD: Int get() = pick(0xFFB91C1C, 0xFFF87171)
    val MOVIE: Int get() = pick(0xFF7C3AED, 0xFFA78BFA)
    val EPISODE: Int get() = pick(0xFF0369A1, 0xFF38BDF8)
    val TRACK: Int get() = pick(0xFFBE185D, 0xFFF472B6)
    val KIND_INK: Int get() = pick(0xFFFFFFFF, 0xFF141413)

    // The same in both: the stars and the dark title banner.
    const val STAR = 0xFFF59E0B.toInt()
    const val HERO = 0xFF1B1B1A.toInt()
    const val HERO_INK = 0xFFF4F3EF.toInt()
    const val HERO_MUTED = 0xB8F4F3EF.toInt()
    const val HERO_LINK = 0xFFFED7AA.toInt()

    /** A movie's, episode's or track's colour. */
    fun kind(k: String): Int = when (k) {
        "movie" -> MOVIE
        "episode", "show", "season" -> EPISODE
        "track" -> TRACK
        else -> MUTED
    }
}

const val MATCH = ViewGroup.LayoutParams.MATCH_PARENT
const val WRAP = ViewGroup.LayoutParams.WRAP_CONTENT

/** Lays its children out in rows, wrapping like the site's button rows. */
class Flow(c: Context, private val gapPx: Int) : ViewGroup(c) {
    override fun onMeasure(widthSpec: Int, heightSpec: Int) {
        val max = MeasureSpec.getSize(widthSpec) - paddingLeft - paddingRight
        var x = 0
        var y = 0
        var line = 0
        for (i in 0 until childCount) {
            val v = getChildAt(i)
            if (v.visibility == GONE) continue
            measureChild(v, MeasureSpec.makeMeasureSpec(max, MeasureSpec.AT_MOST), MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED))
            if (x > 0 && x + v.measuredWidth > max) {
                x = 0
                y += line + gapPx
                line = 0
            }
            x += v.measuredWidth + gapPx
            line = maxOf(line, v.measuredHeight)
        }
        setMeasuredDimension(MeasureSpec.getSize(widthSpec), y + line + paddingTop + paddingBottom)
    }

    override fun onLayout(changed: Boolean, l: Int, t: Int, r: Int, b: Int) {
        val max = r - l - paddingLeft - paddingRight
        var x = 0
        var y = 0
        var line = 0
        for (i in 0 until childCount) {
            val v = getChildAt(i)
            if (v.visibility == GONE) continue
            if (x > 0 && x + v.measuredWidth > max) {
                x = 0
                y += line + gapPx
                line = 0
            }
            v.layout(paddingLeft + x, paddingTop + y, paddingLeft + x + v.measuredWidth, paddingTop + y + v.measuredHeight)
            x += v.measuredWidth + gapPx
            line = maxOf(line, v.measuredHeight)
        }
    }
}

/** Builds the app's views in code, in the site's look: cards, pills and big touch targets. */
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
        RippleDrawable(ColorStateList.valueOf(if (C.dark) 0x33FFFFFF else 0x22000000), base, base ?: rounded(0xFFFFFFFF.toInt(), radius))

    fun clip(v: View, radius: Int) {
        v.clipToOutline = true
        v.outlineProvider = object : ViewOutlineProvider() {
            override fun getOutline(view: View, outline: Outline) {
                outline.setRoundRect(0, 0, view.width, view.height, dp(radius).toFloat())
            }
        }
    }

    fun text(s: CharSequence, size: Float = 15f, color: Int = C.INK, bold: Boolean = false): TextView = TextView(c).apply {
        text = s
        textSize = size
        setTextColor(color)
        if (bold) typeface = Typeface.create("sans-serif-medium", Typeface.NORMAL)
        setLineSpacing(dp(2).toFloat(), 1f)
    }

    /** A page title, like the site's h1. */
    fun title(s: String): TextView = text(s, 24f, C.INK, true).apply {
        letterSpacing = -0.02f
        setPadding(dp(2), dp(4), dp(2), dp(6))
    }

    /** A section heading, like the site's h2. */
    fun heading(s: String): TextView = text(s, 17f, C.INK, true).apply {
        letterSpacing = -0.01f
        setPadding(dp(2), dp(22), dp(2), dp(10))
    }

    /** The site's buttons: filled orange, or a "ghost" with a thin border. [on] marks a ghost that is switched on. */
    fun button(label: String, primary: Boolean = true, on: Boolean = false, onClick: () -> Unit): TextView {
        val fg = when {
            primary -> C.ACCENT_INK
            on -> C.ACCENT
            else -> C.INK
        }
        return text(label, 15f, fg, true).apply {
            gravity = Gravity.CENTER
            minHeight = dp(46)
            setPadding(dp(16), dp(8), dp(16), dp(8))
            background = pressable(if (primary) rounded(C.ACCENT, 8) else rounded(C.PANEL, 8, if (on) C.ACCENT else C.LINE), 8)
            isClickable = true
            isFocusable = true
            setOnClickListener { onClick() }
        }
    }

    /** A button for the dark title banner. */
    fun heroButton(label: String, primary: Boolean = false, on: Boolean = false, onClick: () -> Unit): TextView =
        text(label, 15f, if (primary) 0xFF1C1C1A.toInt() else if (on) C.HERO_LINK else 0xFFFFFFFF.toInt(), true).apply {
            gravity = Gravity.CENTER
            minHeight = dp(44)
            setPadding(dp(14), dp(8), dp(14), dp(8))
            background = RippleDrawable(ColorStateList.valueOf(0x33FFFFFF),
                if (primary) rounded(0xFFFB923C.toInt(), 8) else rounded(if (on) 0x29FB923C else 0x0FFFFFFF, 8, if (on) 0xFFFDBA74.toInt() else 0x59FFFFFF),
                null)
            isClickable = true
            setOnClickListener { onClick() }
        }

    fun flow(gap: Int = 8): Flow = Flow(c, dp(gap))

    fun vbox(): LinearLayout = LinearLayout(c).apply { orientation = LinearLayout.VERTICAL }

    fun hbox(): LinearLayout = LinearLayout(c).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
    }

    /** The site's card and panel: white (or dark grey), a thin border, round corners. */
    fun card(): LinearLayout = vbox().apply {
        background = rounded(C.PANEL, 14, C.LINE)
        setPadding(dp(16), dp(12), dp(16), dp(12))
        elevation = dp(1).toFloat()
    }

    /** A stat card: a small label over a big number. */
    fun stat(value: String, label: String): LinearLayout = card().apply {
        setPadding(dp(16), dp(12), dp(16), dp(12))
        addView(text(label, 13f, C.MUTED))
        addView(text(value, 24f, C.INK, true).apply { letterSpacing = -0.01f })
    }

    /** A page: scrolls, with room at the sides. */
    fun page(): Pair<ScrollView, LinearLayout> {
        val inner = vbox().apply { setPadding(dp(16), dp(12), dp(16), dp(32)) }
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

    /** The site's poster stand-in: the first letter on the kind's colour, with the poster on top when there is one. */
    fun thumb(name: String, kind: String, widthDp: Int = 34, poster: String = ""): FrameLayout {
        val k = C.kind(kind)
        val box = FrameLayout(c).apply {
            background = GradientDrawable(GradientDrawable.Orientation.TL_BR, intArrayOf(blend(k, C.PANEL, .55f), blend(k, C.PANEL, .25f))).apply {
                cornerRadius = dp(6).toFloat()
            }
            layoutParams = LinearLayout.LayoutParams(dp(widthDp), dp(widthDp * 3 / 2))
        }
        clip(box, 6)
        val letter = name.trim().firstOrNull { it.isLetterOrDigit() }?.uppercaseChar()?.toString() ?: "•"
        box.addView(text(letter, widthDp * 0.42f, 0xFFFFFFFF.toInt(), true).apply {
            gravity = Gravity.CENTER
            setShadowLayer(dp(2).toFloat(), 0f, dp(1).toFloat(), 0x59000000)
        }, FrameLayout.LayoutParams(MATCH, MATCH))
        if (poster.isNotEmpty()) {
            val img = ImageView(c).apply { scaleType = ImageView.ScaleType.CENTER_CROP }
            box.addView(img, FrameLayout.LayoutParams(MATCH, MATCH))
            Images.load(c, poster, img, dp(widthDp * 2))
        }
        return box
    }

    /** A row to tap: an optional poster, a title, a line or two under it, and an optional note at the right. */
    fun row(title: CharSequence, sub: CharSequence? = null, note: CharSequence? = null, noteColor: Int = C.ACCENT,
            lead: View? = null, onClick: (() -> Unit)? = null): LinearLayout {
        val row = hbox().apply {
            minimumHeight = dp(60)
            setPadding(dp(4), dp(10), dp(4), dp(10))
        }
        if (lead != null) row.addView(lead, (lead.layoutParams as? LinearLayout.LayoutParams ?: LinearLayout.LayoutParams(WRAP, WRAP)).apply { marginEnd = dp(12) })
        val texts = vbox()
        texts.addView(text(title, 15f, C.INK, true).apply {
            maxLines = 2
            ellipsize = TextUtils.TruncateAt.END
            tapLinks(this)
        })
        if (!sub.isNullOrEmpty()) texts.addView(text(sub, 13f, C.MUTED).apply {
            maxLines = 3
            ellipsize = TextUtils.TruncateAt.END
            tapLinks(this)
        })
        row.addView(texts, LinearLayout.LayoutParams(0, WRAP, 1f))
        if (!note.isNullOrEmpty()) row.addView(text(note, 13f, noteColor, true).apply {
            setPadding(dp(10), 0, 0, 0)
            gravity = Gravity.END
        })
        if (onClick != null) {
            row.addView(text("›", 24f, C.MUTED).apply { setPadding(dp(10), 0, dp(2), dp(3)) })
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
            FrameLayout.LayoutParams(dp(44), dp(44), Gravity.CENTER))
    }

    /** The site's tag: a small upper-case pill. Filled for a kind of title, outlined otherwise. */
    fun tag(s: String, color: Int, filled: Boolean = false): TextView = text(s.uppercase(Locale.getDefault()), 11f, if (filled) C.KIND_INK else color, true).apply {
        letterSpacing = 0.04f
        background = if (filled) rounded(color, 99) else rounded(0, 99, color)
        setPadding(dp(8), dp(1), dp(8), dp(2))
    }

    fun kindTag(kind: String): TextView = tag(when (kind) {
        "show", "season" -> "show"
        else -> kind
    }, C.kind(kind), true)

    /** The site's pill row: the picked one is filled in ink. */
    fun chips(options: List<Pair<String, String>>, selected: String, onPick: (String) -> Unit): View {
        val box = hbox().apply { setPadding(0, dp(4), 0, dp(4)) }
        for ((value, label) in options) {
            val on = value == selected
            box.addView(text(label, 14f, if (on) C.PANEL else C.INK, true).apply {
                gravity = Gravity.CENTER
                minHeight = dp(40)
                setPadding(dp(16), dp(4), dp(16), dp(4))
                background = pressable(if (on) rounded(C.INK, 99) else rounded(C.PANEL, 99, C.LINE), 99)
                isClickable = true
                setOnClickListener { if (!on) onPick(value) }
            }, LinearLayout.LayoutParams(WRAP, WRAP).apply { marginEnd = dp(6) })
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

    /** The site's dark title banner: the poster blurred behind, the poster, and the words. Returns the banner and its body. */
    fun hero(poster: String, eyebrow: String, name: String): Pair<FrameLayout, LinearLayout> {
        val hero = FrameLayout(c).apply { background = rounded(C.HERO, 14) }
        clip(hero, 14)
        if (poster.isNotEmpty()) {
            val bg = ImageView(c).apply {
                scaleType = ImageView.ScaleType.CENTER_CROP
                alpha = 0.75f
                if (Build.VERSION.SDK_INT >= 31) setRenderEffect(RenderEffect.createBlurEffect(dp(28).toFloat(), dp(28).toFloat(), Shader.TileMode.CLAMP))
                else alpha = 0.3f
            }
            hero.addView(bg, FrameLayout.LayoutParams(MATCH, MATCH))
            Images.load(c, poster, bg, dp(200))
        }
        hero.addView(View(c).apply {
            background = GradientDrawable(GradientDrawable.Orientation.TOP_BOTTOM, intArrayOf(0xB30C0C0B.toInt(), 0xD90C0C0B.toInt(), 0xF00C0C0B.toInt()))
        }, FrameLayout.LayoutParams(MATCH, MATCH))
        val body = vbox().apply { setPadding(dp(16), dp(18), dp(16), dp(16)) }
        val top = hbox().apply { gravity = Gravity.BOTTOM }
        if (poster.isNotEmpty()) {
            val img = ImageView(c).apply {
                scaleType = ImageView.ScaleType.CENTER_CROP
                background = rounded(0xFF2A2A27.toInt(), 10)
                elevation = dp(6).toFloat()
                contentDescription = "Poster"
            }
            clip(img, 10)
            top.addView(img, LinearLayout.LayoutParams(dp(104), dp(156)).apply { marginEnd = dp(16) })
            Images.load(c, poster, img, dp(208))
        }
        val words = vbox()
        if (eyebrow.isNotEmpty()) words.addView(text(eyebrow, 13f, C.HERO_MUTED))
        words.addView(text(name, 26f, 0xFFFFFFFF.toInt(), true).apply {
            letterSpacing = -0.025f
            setLineSpacing(0f, 1.05f)
        })
        top.addView(words, LinearLayout.LayoutParams(0, WRAP, 1f))
        body.addView(top)
        hero.addView(body, FrameLayout.LayoutParams(MATCH, WRAP))
        return hero to body
    }

    /** A small pill on the banner: plain, the score (amber), or a kind. */
    fun heroChip(s: String, fill: Int = 0x1FFFFFFF, ink: Int = C.HERO_INK): TextView = text(s, 13f, ink, fill != 0x1FFFFFFF).apply {
        background = rounded(fill, 99, if (fill == 0x1FFFFFFF) 0x29FFFFFF else 0)
        setPadding(dp(10), dp(2), dp(10), dp(3))
    }

    /** A plain message, with buttons under it, like the site's empty states. */
    fun message(title: String, body: String?, vararg buttons: Pair<String, () -> Unit>): View {
        val box = vbox().apply {
            gravity = Gravity.CENTER
            setPadding(dp(28), dp(28), dp(28), dp(28))
        }
        box.addView(text(title, 18f, C.INK, true).apply { gravity = Gravity.CENTER })
        if (!body.isNullOrEmpty()) box.addView(text(body, 15f, C.MUTED).apply {
            gravity = Gravity.CENTER
            setPadding(0, dp(8), 0, dp(8))
        })
        buttons.forEachIndexed { i, (label, go) ->
            box.addView(button(label, i == 0, onClick = go), LinearLayout.LayoutParams(MATCH, WRAP).apply { topMargin = dp(12) })
        }
        return ScrollView(c).apply {
            isFillViewport = true
            addView(box, FrameLayout.LayoutParams(MATCH, WRAP))
        }
    }

    /** An empty card, like the site's "Nothing here yet". */
    fun empty(title: String, body: String? = null): LinearLayout = card().apply {
        gravity = Gravity.CENTER_HORIZONTAL
        setPadding(dp(16), dp(22), dp(16), dp(22))
        addView(text(title, 15f, C.INK, true).apply { gravity = Gravity.CENTER })
        if (!body.isNullOrEmpty()) addView(text(body, 14f, C.MUTED).apply {
            gravity = Gravity.CENTER
            setPadding(0, dp(4), 0, 0)
        })
    }

    companion object {
        /** [a] mixed into [b]: [amount] of a. */
        fun blend(a: Int, b: Int, amount: Float): Int {
            fun ch(x: Int, s: Int) = (x shr s) and 0xFF
            fun mix(s: Int) = (ch(a, s) * amount + ch(b, s) * (1 - amount)).toInt()
            return (0xFF shl 24) or (mix(16) shl 16) or (mix(8) shl 8) or mix(0)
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

    /** [day] inside a sentence: "today", not "Today". Other dates stay as they are. */
    fun dayIn(unix: Long): String = inline(day(unix))

    /** [whenText] inside a sentence: "today 20:20". */
    fun whenIn(unix: Long): String = inline(whenText(unix))

    private fun inline(s: String): String =
        if (s.startsWith("Today") || s.startsWith("Yesterday") || s.startsWith("Tomorrow")) s.replaceFirstChar { it.lowercase() } else s

    fun whenText(unix: Long): String = if (unix <= 0) "" else day(unix) + " " + time(unix)

    /** A rating as the site writes it: "8" or "7.5". */
    fun score(r: Double): String = if (r == Math.floor(r)) r.toLong().toString() else String.format(Locale.US, "%.1f", r)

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

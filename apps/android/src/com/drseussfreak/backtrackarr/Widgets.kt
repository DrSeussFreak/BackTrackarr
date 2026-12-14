package com.drseussfreak.backtrackarr

import android.app.PendingIntent
import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.graphics.Typeface
import android.os.Bundle
import android.text.SpannableStringBuilder
import android.text.Spanned
import android.text.style.ForegroundColorSpan
import android.text.style.RelativeSizeSpan
import android.text.style.StyleSpan
import android.view.View
import android.widget.RemoteViews
import org.json.JSONObject
import java.util.Calendar
import java.util.Locale

/**
 * Home-screen widgets. Each reads one of the server's /api answers with the
 * sign-in the app already has, so there is nothing to set up, and only reads.
 *
 * Refreshing: Android's update period (30 minutes, the shortest it allows),
 * the ↻ button, and when the app goes to the background. Updates that come
 * within two minutes of the last fetch reuse it, so nothing polls.
 * When the server can't be reached the last good answer stays, marked
 * "Offline"; with none yet, a plain reason why.
 */
abstract class BaseWidget : AppWidgetProvider() {
    /** The widget's heading. */
    abstract fun title(c: Context): String

    /** Where a tap opens the app: one of MainActivity's OPEN targets. */
    abstract val opens: String

    open val layout: Int get() = R.layout.widget_list

    /** The site section this widget shows, if hiding that section should quiet it. */
    open val section: String? get() = null

    /** Fetches the data, off the main thread. */
    abstract fun fetch(c: Context): JSONObject

    /** Lays the data out as text for a widget about [rows] lines tall. */
    open fun body(c: Context, data: JSONObject, rows: Int): CharSequence = ""

    /** Fills [views] from [data]. Most widgets set their text body. */
    open fun fill(c: Context, views: RemoteViews, data: JSONObject, rows: Int) {
        views.setTextViewText(R.id.widget_body, body(c, data, rows))
    }

    /** Shows why there is nothing to show. */
    open fun problem(views: RemoteViews, text: String) {
        views.setTextViewText(R.id.widget_body, text)
    }

    private val key: String get() = javaClass.simpleName

    override fun onUpdate(c: Context, manager: AppWidgetManager, ids: IntArray) = update(c, manager, ids, force = false)

    override fun onAppWidgetOptionsChanged(c: Context, manager: AppWidgetManager, id: Int, options: Bundle) =
        update(c, manager, intArrayOf(id), force = false) // resized: lay out again, from the last answer

    override fun onReceive(c: Context, intent: Intent) {
        if (intent.action == REFRESH) {
            val manager = AppWidgetManager.getInstance(c)
            update(c, manager, manager.getAppWidgetIds(ComponentName(c, javaClass)), force = true)
            return
        }
        super.onReceive(c, intent)
    }

    private fun update(c: Context, manager: AppWidgetManager, ids: IntArray, force: Boolean) {
        if (ids.isEmpty()) return
        val pending = goAsync() // the fetch must not run on the main thread
        Api.pool.execute {
            try {
                C.use(c) // light or dark, as the phone is
                if (force) for (id in ids) manager.updateAppWidget(id, frame(c).apply { setTextViewText(R.id.widget_time, "Updating…") })
                val p = Api.prefs(c)
                val at = p.getLong("widget_at_$key", 0)
                val cached = p.getString("widget_data_$key", null)?.let { try { JSONObject(it) } catch (e: Exception) { null } }
                var data = cached
                var error: String? = null
                if (force || cached == null || System.currentTimeMillis() - at > FRESH_MS) {
                    try {
                        data = fetch(c)
                        p.edit().putString("widget_data_$key", data.toString()).putLong("widget_at_$key", System.currentTimeMillis()).apply()
                    } catch (e: ApiError) {
                        error = when (e.code) {
                            Api.NO_SERVER -> "Open BackTrackarr and enter your server's address."
                            Api.AUTH, 403 -> "Open BackTrackarr and sign in."
                            Api.NETWORK, 502, 503, 504 -> "Can't reach your server. Tap ↻ to try again."
                            else -> "The server answered ${e.code}. Tap ↻ to try again."
                        }
                    } catch (e: Exception) {
                        error = "Can't reach your server. Tap ↻ to try again."
                    }
                }
                val when_ = p.getLong("widget_at_$key", 0)
                for (id in ids) {
                    val views = frame(c)
                    val rows = rows(manager, id)
                    val d = data
                    val off = section?.takeIf { it in hiddenSections(c) }
                    if (off != null) {
                        problem(views, "${title(c)} is hidden in BackTrackarr. Show it again from Admin → Sections, then tap ↻.")
                        views.setTextViewText(R.id.widget_time, "")
                    } else if (d != null) {
                        fill(c, views, d, rows)
                        views.setTextViewText(R.id.widget_time, (if (error != null) "Offline · " else "") + Fmt.time(when_ / 1000))
                    } else {
                        problem(views, error ?: "Loading…")
                        views.setTextViewText(R.id.widget_time, "")
                    }
                    manager.updateAppWidget(id, views)
                }
            } finally {
                pending.finish()
            }
        }
    }

    /** About how many lines of text fit, from the widget's size. */
    private fun rows(manager: AppWidgetManager, id: Int): Int {
        val h = manager.getAppWidgetOptions(id)?.getInt(AppWidgetManager.OPTION_APPWIDGET_MAX_HEIGHT) ?: 0
        return if (h <= 0) 6 else ((h - 40) / 17).coerceIn(2, 20)
    }

    /** The views with the heading, the tap and the refresh button set up. */
    private fun frame(c: Context): RemoteViews {
        val views = RemoteViews(c.packageName, layout)
        views.setTextViewText(R.id.widget_title, title(c))
        views.setOnClickPendingIntent(R.id.widget_root, openApp(c, opens))
        val refresh = Intent(c, javaClass).setAction(REFRESH)
        views.setOnClickPendingIntent(R.id.widget_refresh,
            PendingIntent.getBroadcast(c, key.hashCode(), refresh, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE))
        return views
    }

    companion object {
        const val REFRESH = "com.drseussfreak.backtrackarr.WIDGET_REFRESH"
        private const val FRESH_MS = 2 * 60 * 1000L

        val all = listOf(UpNextWidget::class.java, NowPlayingWidget::class.java, ComingSoonWidget::class.java,
            TodayWidget::class.java, StatsWidget::class.java, WatchlistWidget::class.java, QuickWidget::class.java)

        /** Opens the app at one of its screens. */
        fun openApp(c: Context, to: String): PendingIntent {
            val open = Intent(c, MainActivity::class.java).setAction(MainActivity.OPEN).putExtra("to", to)
                .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            return PendingIntent.getActivity(c, to.hashCode(), open, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        }

        /** Asks every placed widget to update. Fresh answers are reused, so this is cheap. */
        fun refreshAll(c: Context) {
            val manager = AppWidgetManager.getInstance(c)
            for (cls in all) {
                val ids = manager.getAppWidgetIds(ComponentName(c, cls))
                if (ids.isEmpty()) continue
                c.sendBroadcast(Intent(c, cls).setAction(AppWidgetManager.ACTION_APPWIDGET_UPDATE)
                    .putExtra(AppWidgetManager.EXTRA_APPWIDGET_IDS, ids))
            }
        }

        /** Sections hidden on the website, as the app last heard. */
        fun hiddenSections(c: Context): Set<String> = Api.prefs(c).getStringSet("hidden_sections", null) ?: emptySet()

        /** Whose plays: the person picked in the app, else the server's main person. */
        fun person(c: Context): String? = Api.prefs(c).getString("person", null)?.takeIf { it != "all" }

        fun heading(text: SpannableStringBuilder, title: String) {
            if (text.isNotEmpty()) text.append("\n")
            val start = text.length
            text.append(title).append("\n")
            text.setSpan(ForegroundColorSpan(C.MUTED), start, text.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            text.setSpan(RelativeSizeSpan(0.85f), start, text.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
        }

        fun line(text: SpannableStringBuilder, main: String, note: String, noteColor: Int = C.ACCENT) {
            val start = text.length
            text.append(main)
            text.setSpan(StyleSpan(Typeface.BOLD), start, text.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            if (note.isNotEmpty()) {
                val at = text.length
                text.append("  ").append(note)
                text.setSpan(ForegroundColorSpan(noteColor), at, text.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            }
            text.append("\n")
        }

        fun muted(text: SpannableStringBuilder, s: String) {
            val start = text.length
            text.append(s)
            text.setSpan(ForegroundColorSpan(C.MUTED), start, text.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
        }

        /** When something comes out: "Today 21:00", "Tomorrow", "Fri 12 Dec". */
        fun whenOut(s: JSONObject): String {
            val at = s.optLong("at")
            return if (s.optBoolean("date_only")) Fmt.day(at) else Fmt.whenText(at)
        }
    }
}

// ---------- Continue watching (the original widget; its name stays so placed widgets keep working) ----------

class UpNextWidget : BaseWidget() {
    override fun title(c: Context) = c.getString(R.string.widget_title)
    override val opens get() = "home"
    override fun fetch(c: Context): JSONObject = Api.json(c, "/api/upnext" + Api.query("user" to person(c)))

    override fun body(c: Context, data: JSONObject, rows: Int): CharSequence {
        val text = SpannableStringBuilder()
        var left = rows
        val episodes = data.list("episodes")
        if (episodes.isNotEmpty()) {
            heading(text, "Next episodes")
            for (e in episodes.take(maxOf(1, minOf(5, left - 1)))) {
                val more = e.optInt("more")
                line(text, e.optString("show") + "  " + Fmt.ep(e.optInt("season"), e.optInt("episode")), if (more > 0) "+$more more" else "")
            }
            left -= 1 + minOf(episodes.size, maxOf(1, minOf(5, left - 1)))
        }
        val movies = data.list("movies")
        if (movies.isNotEmpty() && left >= 3) {
            heading(text, "Sequels and prequels")
            val shown = minOf(movies.size, 3, left - 2)
            for (m in movies.take(shown)) line(text, m.optString("title"), m.optString("kind"))
            left -= 2 + shown
        }
        val soon = data.list("coming_soon")
        if (soon.isNotEmpty() && left >= 3) {
            heading(text, "Coming soon")
            for (s in soon.take(minOf(4, left - 2))) line(text, s.optString("title"), whenOut(s))
        }
        return if (text.isEmpty()) "You're caught up, and nothing is due soon." else text
    }
}

// ---------- Now playing: who is watching what ----------

class NowPlayingWidget : BaseWidget() {
    override fun title(c: Context) = "Now playing"
    override val opens get() = "nowplaying"
    override fun fetch(c: Context): JSONObject = Api.json(c, "/api/now-playing")

    override fun body(c: Context, data: JSONObject, rows: Int): CharSequence {
        val items = data.list("items")
        if (items.isEmpty()) return "Nothing is playing."
        val text = SpannableStringBuilder()
        val each = if (rows >= items.size * 2) 2 else 1
        for (p in items.take(maxOf(1, rows / each))) {
            val m = p.optJSONObject("media") ?: JSONObject()
            val paused = p.optString("state") == "pause"
            line(text, (if (paused) "❚❚ " else "▶ ") + p.optString("display").ifEmpty { Fmt.mediaMain(m) },
                String.format(Locale.US, "%.0f%%", p.optDouble("progress", 0.0)), if (paused) C.MUTED else C.OK)
            if (each == 2) {
                muted(text, listOf(Names.shown(c, p.optString("user")), playerLabel(p)).filter { it.isNotEmpty() }.joinToString(" · "))
                text.append("\n")
            }
        }
        return text
    }
}

// ---------- Coming soon: the next two days ----------

class ComingSoonWidget : BaseWidget() {
    override fun title(c: Context) = "Coming soon"
    override val opens get() = "calendar"
    override val section: String? get() = "calendar"
    override fun fetch(c: Context): JSONObject = Api.json(c, "/api/upnext" + Api.query("user" to person(c)))

    override fun body(c: Context, data: JSONObject, rows: Int): CharSequence {
        val now = System.currentTimeMillis() / 1000
        val items = data.list("coming_soon").filter { it.optLong("at") in (now - 12 * 3600)..(now + 2 * 86400) }
            .sortedBy { it.optLong("at") }
        if (items.isEmpty()) return if (data.optBoolean("coming_soon_pending")) "Still asking Sonarr and Radarr…"
            else data.optString("coming_soon_problem").ifEmpty { "Nothing is due in the next two days." }
        val text = SpannableStringBuilder()
        for (s in items.take(rows)) {
            val ready = s.optString("kind") == "episode" && s.optLong("at") <= now && s.optBoolean("here")
            val what = listOf(s.optString("detail"), if (s.optString("kind") == "movie") s.optString("what") else "").filter { it.isNotEmpty() }.joinToString(" · ")
            line(text, s.optString("title") + if (what.isEmpty()) "" else "  $what", if (ready) "✓ Ready" else whenOut(s), if (ready) C.OK else C.ACCENT)
        }
        return text
    }
}

// ---------- Today on the calendar ----------

class TodayWidget : BaseWidget() {
    override fun title(c: Context) = "Today"
    override val opens get() = "calendar"
    override val section: String? get() = "calendar"
    override fun fetch(c: Context): JSONObject = Api.json(c, "/api/upnext" + Api.query("user" to person(c)))

    override fun body(c: Context, data: JSONObject, rows: Int): CharSequence {
        val items = data.list("coming_soon").filter { Fmt.day(it.optLong("at")) == "Today" }.sortedBy { it.optLong("at") }
        if (items.isEmpty()) return "Nothing you follow comes out today. Tap to open the calendar."
        val text = SpannableStringBuilder()
        for (s in items.take(rows)) {
            val time = if (s.optBoolean("date_only")) "" else Fmt.time(s.optLong("at"))
            val detail = s.optString("detail").ifEmpty { s.optString("what") }
            line(text, s.optString("title") + if (detail.isEmpty()) "" else "  $detail", if (s.optBoolean("here")) "✓ Ready" else time,
                if (s.optBoolean("here")) C.OK else C.ACCENT)
        }
        return text
    }
}

// ---------- Stats: this week, this year, every play ----------

class StatsWidget : BaseWidget() {
    override fun title(c: Context) = "Watching"
    override val opens get() = "home"
    override val layout get() = R.layout.widget_stats

    override fun fetch(c: Context): JSONObject {
        val who = person(c)
        val stats = Api.json(c, "/api/stats" + Api.query("user" to who))
        // No weekly total in /api/stats, so count this week's plays from the newest 200.
        val week = Calendar.getInstance().apply {
            set(Calendar.DAY_OF_WEEK, firstDayOfWeek)
            set(Calendar.HOUR_OF_DAY, 0); set(Calendar.MINUTE, 0); set(Calendar.SECOND, 0); set(Calendar.MILLISECOND, 0)
            if (timeInMillis > System.currentTimeMillis()) add(Calendar.DAY_OF_YEAR, -7)
        }.timeInMillis / 1000
        val recent = Api.json(c, "/api/history" + Api.query("user" to who, "limit" to "200"))
        val items = recent.list("items")
        val count = items.count { it.optLong("watched_at") >= week }
        val more = count == items.size && recent.optString("next").isNotEmpty()
        return JSONObject().put("week", count).put("week_more", more)
            .put("year", stats.optLong("this_year")).put("plays", stats.optLong("plays")).put("seconds", stats.optLong("seconds"))
    }

    override fun fill(c: Context, views: RemoteViews, data: JSONObject, rows: Int) {
        views.setTextViewText(R.id.stat_week, Fmt.num(data.optLong("week")) + if (data.optBoolean("week_more")) "+" else "")
        views.setTextViewText(R.id.stat_year, Fmt.num(data.optLong("year")))
        views.setTextViewText(R.id.stat_plays, Fmt.num(data.optLong("plays")))
        views.setTextViewText(R.id.widget_body, Fmt.hours(data.optLong("seconds")) + " watched in all")
        // One cell tall leaves no room for the footer line.
        views.setViewVisibility(R.id.widget_body, if (rows >= 4) View.VISIBLE else View.GONE)
    }
}

// ---------- Watchlist: the next few unwatched ----------

class WatchlistWidget : BaseWidget() {
    override fun title(c: Context) = "Watchlist"
    override val opens get() = "watchlist"
    override val section: String? get() = "watchlist"

    override fun fetch(c: Context): JSONObject = try {
        Api.json(c, "/api/watchlist" + Api.query("filter" to "unwatched"))
    } catch (e: ApiError) {
        // Servers without a watchlist API: the widget still opens the watchlist.
        if (e.code == 404) JSONObject().put("unsupported", true) else throw e
    }

    override fun body(c: Context, data: JSONObject, rows: Int): CharSequence {
        if (data.optBoolean("unsupported")) {
            val text = SpannableStringBuilder()
            line(text, "Tap to open your watchlist", "")
            muted(text, "Your server doesn't share the list with widgets yet.")
            return text
        }
        val items = data.list("items").filter { it.optInt("plays") == 0 }
        if (items.isEmpty()) return "Nothing waiting. Add titles with ☆ Want to watch."
        val text = SpannableStringBuilder()
        for (it in items.take(rows)) {
            val year = it.optInt("year")
            line(text, it.optString("title") + if (year > 0) " ($year)" else "", if (it.optString("kind") == "show") "Show" else "Movie",
                C.kind(it.optString("kind")))
        }
        return text
    }
}

// ---------- Quick actions: search, check in, watchlist, calendar ----------

class QuickWidget : AppWidgetProvider() {
    override fun onUpdate(c: Context, manager: AppWidgetManager, ids: IntArray) {
        val views = RemoteViews(c.packageName, R.layout.widget_quick)
        views.setOnClickPendingIntent(R.id.q_search, BaseWidget.openApp(c, "search"))
        views.setOnClickPendingIntent(R.id.q_checkin, BaseWidget.openApp(c, "checkin"))
        views.setOnClickPendingIntent(R.id.q_watchlist, BaseWidget.openApp(c, "watchlist"))
        views.setOnClickPendingIntent(R.id.q_calendar, BaseWidget.openApp(c, "calendar"))
        val off = BaseWidget.hiddenSections(c) // hidden sections lose their buttons
        views.setViewVisibility(R.id.q_watchlist, if ("watchlist" in off) android.view.View.GONE else android.view.View.VISIBLE)
        views.setViewVisibility(R.id.q_calendar, if ("calendar" in off) android.view.View.GONE else android.view.View.VISIBLE)
        for (id in ids) manager.updateAppWidget(id, views)
    }
}

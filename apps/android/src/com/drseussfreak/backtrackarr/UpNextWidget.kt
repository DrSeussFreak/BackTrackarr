package com.drseussfreak.backtrackarr

import android.app.PendingIntent
import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.graphics.Typeface
import android.text.SpannableStringBuilder
import android.text.Spanned
import android.text.style.ForegroundColorSpan
import android.text.style.RelativeSizeSpan
import android.text.style.StyleSpan
import android.widget.RemoteViews
import org.json.JSONObject
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

/**
 * A home-screen widget for "Continue watching": the next episodes to watch,
 * sequels and prequels, and what is coming soon. It reads the server's
 * /api/upnext with the sign-in the app already has, so there is nothing to
 * set up. It only reads.
 */
class UpNextWidget : AppWidgetProvider() {
    override fun onUpdate(context: Context, manager: AppWidgetManager, ids: IntArray) {
        val pending = goAsync() // the fetch must not run on the main thread
        Api.pool.execute {
            try {
                val body = load(context)
                for (id in ids) manager.updateAppWidget(id, views(context, body))
            } finally {
                pending.finish()
            }
        }
    }

    companion object {
        private const val MUTED = C.MUTED
        private const val ACCENT = C.ACCENT

        /** Asks every placed widget to refresh. */
        fun refreshAll(context: Context) {
            val manager = AppWidgetManager.getInstance(context)
            val ids = manager.getAppWidgetIds(ComponentName(context, UpNextWidget::class.java))
            if (ids.isEmpty()) return
            context.sendBroadcast(Intent(context, UpNextWidget::class.java)
                .setAction(AppWidgetManager.ACTION_APPWIDGET_UPDATE)
                .putExtra(AppWidgetManager.EXTRA_APPWIDGET_IDS, ids))
        }

        private fun views(context: Context, body: CharSequence): RemoteViews {
            val views = RemoteViews(context.packageName, R.layout.widget_upnext)
            views.setTextViewText(R.id.widget_body, body)
            views.setTextViewText(R.id.widget_time, SimpleDateFormat("HH:mm", Locale.getDefault()).format(Date()))
            val open = Intent(context, MainActivity::class.java).setFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            views.setOnClickPendingIntent(R.id.widget_root,
                PendingIntent.getActivity(context, 0, open, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE))
            return views
        }

        /** Fetches the lists and lays them out as text, or says plainly why it can't. */
        private fun load(context: Context): CharSequence = try {
            render(Api.json(context, "/api/upnext"))
        } catch (e: ApiError) {
            when (e.code) {
                Api.NO_SERVER -> "Open BackTrackarr and enter your server's address."
                Api.AUTH, 403 -> "Open BackTrackarr and sign in."
                Api.NETWORK -> "Couldn't reach your server. Tap to open the app."
                else -> "The server answered ${e.code}. Tap to open the app."
            }
        } catch (e: Exception) {
            "Couldn't reach your server. Tap to open the app."
        }

        fun render(data: JSONObject): CharSequence {
            val text = SpannableStringBuilder()
            val episodes = data.list("episodes")
            if (episodes.isNotEmpty()) {
                heading(text, "Next episodes")
                for (e in episodes.take(4)) {
                    val more = e.optInt("more")
                    line(text, e.optString("show") + "  " + Fmt.ep(e.optInt("season"), e.optInt("episode")), if (more > 0) "+$more more" else "")
                }
            }
            val movies = data.list("movies")
            if (movies.isNotEmpty()) {
                heading(text, "Sequels and prequels")
                for (m in movies.take(3)) line(text, m.optString("title"), m.optString("kind"))
            }
            val soon = data.list("coming_soon")
            if (soon.isNotEmpty()) {
                heading(text, "Coming soon")
                val day = SimpleDateFormat("EEE d MMM", Locale.getDefault())
                for (s in soon.take(4)) line(text, s.optString("title"), day.format(Date(s.optLong("at") * 1000L)))
            }
            return if (text.isEmpty()) "You're caught up, and nothing is due soon." else text
        }

        private fun heading(text: SpannableStringBuilder, title: String) {
            if (text.isNotEmpty()) text.append("\n")
            val start = text.length
            text.append(title.uppercase(Locale.getDefault())).append("\n")
            text.setSpan(ForegroundColorSpan(MUTED), start, text.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            text.setSpan(RelativeSizeSpan(0.8f), start, text.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
        }

        private fun line(text: SpannableStringBuilder, main: String, note: String) {
            val start = text.length
            text.append(main)
            text.setSpan(StyleSpan(Typeface.BOLD), start, text.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            if (note.isNotEmpty()) {
                val at = text.length
                text.append("  ").append(note)
                text.setSpan(ForegroundColorSpan(ACCENT), at, text.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            }
            text.append("\n")
        }
    }
}

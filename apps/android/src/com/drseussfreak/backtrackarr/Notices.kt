package com.drseussfreak.backtrackarr

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent

/**
 * BackTrackarr's notices on the phone: the same ones that go to Discord
 * (grabbed, imported, health, Tautulli, Plex and the rest), as Android
 * notifications. A kind muted or paused in the notification center stays
 * quiet here too, and one posted silently arrives without a sound. Tapping
 * one opens its page, where it can be dismissed or its kind paused or
 * muted. Checked about every 15 minutes, and whenever the app is opened.
 */
object Notices {
    private const val CHANNEL = "notices"
    private const val QUIET = "notices_quiet"

    private fun opener(c: Context, code: Int, to: String): PendingIntent =
        PendingIntent.getActivity(c, code, Intent(c, MainActivity::class.java).setAction(MainActivity.OPEN).putExtra("to", to)
            .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)

    fun enabled(c: Context): Boolean = Api.prefs(c).getBoolean("notices", true)

    fun setEnabled(c: Context, on: Boolean) {
        Api.prefs(c).edit().putBoolean("notices", on).apply()
        Alerts.schedule(c)
    }

    /** Shows what came in since the last look. The very first look only notes where things stand. */
    fun check(c: Context) {
        val prefs = Api.prefs(c)
        val seen = prefs.getLong("notice_last", -1)
        val data = Api.json(c, "/api/notices?after=" + maxOf(seen, 0))
        val last = data.optLong("last")
        prefs.edit().putLong("notice_last", maxOf(last, seen)).apply()
        val fresh = data.list("notices")
        if (seen < 0 || fresh.isEmpty() || !Alerts.allowed(c)) return
        val manager = c.getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(NotificationChannel(CHANNEL, "BackTrackarr notices", NotificationManager.IMPORTANCE_DEFAULT).apply {
            description = "What your apps report: grabs, imports, problems and the rest, as on Discord"
        })
        manager.createNotificationChannel(NotificationChannel(QUIET, "BackTrackarr notices, silent", NotificationManager.IMPORTANCE_LOW).apply {
            description = "The kinds set to Silent in the notification center: shown, without a sound"
        })
        // Oldest first, so they read in order; a burst shows its newest few.
        for (n in fresh.take(8).reversed()) {
            val id = n.optLong("id")
            val page = n.optString("page").ifEmpty { "/notices/$id" }
            val kind = n.optString("kind")
            val note = Notification.Builder(c, if (n.optBoolean("silent")) QUIET else CHANNEL)
                .setSmallIcon(R.drawable.ic_stat_tv)
                .setColor(C.ACCENT)
                .setContentTitle(n.optString("title"))
                .setContentText(if (kind.isEmpty()) n.optString("from") else n.optString("from") + " · " + kind)
                .setWhen(n.optLong("at") * 1000)
                .setShowWhen(true)
                .setGroup(CHANNEL)
                .setContentIntent(opener(c, 6000 + (id % 1000).toInt(), page))
                .setAutoCancel(true)
                .build()
            manager.notify(5000 + (id % 1000).toInt(), note)
        }
        if (fresh.size > 1) {
            manager.notify(4999, Notification.Builder(c, CHANNEL)
                .setSmallIcon(R.drawable.ic_stat_tv)
                .setColor(C.ACCENT)
                .setContentTitle("BackTrackarr")
                .setContentText("${fresh.size} new notices")
                .setGroup(CHANNEL)
                .setGroupSummary(true)
                .setContentIntent(opener(c, 4202, "/notices"))
                .setAutoCancel(true)
                .build())
        }
    }
}

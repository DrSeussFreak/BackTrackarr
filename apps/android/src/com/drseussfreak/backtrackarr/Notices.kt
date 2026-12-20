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
 * notifications. A kind muted on the Notifications page stays quiet here
 * too. Checked about every 15 minutes, and whenever the app is opened.
 */
object Notices {
    private const val CHANNEL = "notices"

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
        val open = PendingIntent.getActivity(c, 4202, Intent(c, MainActivity::class.java).setFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        // Oldest first, so they read in order; a burst shows its newest few.
        for (n in fresh.take(8).reversed()) {
            val note = Notification.Builder(c, CHANNEL)
                .setSmallIcon(R.drawable.ic_stat_tv)
                .setColor(C.ACCENT)
                .setContentTitle(n.optString("title"))
                .setContentText(n.optString("from"))
                .setWhen(n.optLong("at") * 1000)
                .setShowWhen(true)
                .setGroup(CHANNEL)
                .setContentIntent(open)
                .setAutoCancel(true)
                .build()
            manager.notify(5000 + (n.optLong("id") % 1000).toInt(), note)
        }
        if (fresh.size > 1) {
            manager.notify(4999, Notification.Builder(c, CHANNEL)
                .setSmallIcon(R.drawable.ic_stat_tv)
                .setColor(C.ACCENT)
                .setContentTitle("BackTrackarr")
                .setContentText("${fresh.size} new notices")
                .setGroup(CHANNEL)
                .setGroupSummary(true)
                .setContentIntent(open)
                .setAutoCancel(true)
                .build())
        }
    }
}

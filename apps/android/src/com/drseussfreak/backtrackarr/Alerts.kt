package com.drseussfreak.backtrackarr

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobScheduler
import android.app.job.JobService
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import org.json.JSONObject
import java.util.concurrent.TimeUnit

/** The background check: Android runs it about every 15 minutes while alerts or notices are on. */
class UpNextJob : JobService() {
    override fun onStartJob(params: JobParameters): Boolean {
        if (!Alerts.enabled(this) && !Notices.enabled(this) && !Requests.enabled(this)) return false
        val context = applicationContext
        Api.pool.execute {
            try {
                // Each on its own: one failing doesn't stop the other.
                if (Notices.enabled(context)) runCatching { Notices.check(context) }
                if (Requests.enabled(context)) runCatching { Requests.check(context) }
                if (Alerts.enabled(context) && Alerts.due(context)) Alerts.check(context)
            } catch (e: Exception) {
                // offline, signed out or the server is busy: try again next time
            } finally {
                jobFinished(params, false)
            }
        }
        return true
    }

    override fun onStopJob(params: JobParameters): Boolean = true
}

/**
 * New episode alerts: a notification when the next episode of a show the
 * main person is watching becomes ready to watch in /api/upnext.
 */
object Alerts {
    private const val JOB_ID = 4101
    private const val CHANNEL = "new_episodes"

    fun enabled(c: Context): Boolean = Api.prefs(c).getBoolean("alerts", true)

    fun setEnabled(c: Context, on: Boolean) {
        Api.prefs(c).edit().putBoolean("alerts", on).apply()
        schedule(c)
    }

    /** Notifications are allowed by Android (asked for on Android 13 and later). */
    fun allowed(c: Context): Boolean {
        if (Build.VERSION.SDK_INT >= 33 && c.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return false
        return c.getSystemService(NotificationManager::class.java).areNotificationsEnabled()
    }

    /** New episodes are still looked for about once an hour, though the job runs more often for notices. */
    fun due(c: Context): Boolean = System.currentTimeMillis() / 1000 - Api.prefs(c).getLong("alert_at", 0) >= 55 * 60

    fun schedule(c: Context) {
        val jobs = c.getSystemService(JobScheduler::class.java)
        if ((!enabled(c) && !Notices.enabled(c) && !Requests.enabled(c)) || Api.server(c).isEmpty()) {
            jobs.cancel(JOB_ID)
            return
        }
        val every = TimeUnit.MINUTES.toMillis(15) // the shortest Android allows
        if (jobs.getPendingJob(JOB_ID)?.intervalMillis == every) return // keep its place in the schedule
        try {
            jobs.schedule(JobInfo.Builder(JOB_ID, ComponentName(c, UpNextJob::class.java))
                .setPeriodic(every)
                .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
                .setPersisted(true)
                .build())
        } catch (e: RuntimeException) {
            // a phone that refuses background jobs still has the rest of the app
        }
    }

    /**
     * Compares the next episodes with the last check. An episode counts as new
     * when it reached Plex since then, or (when Plex didn't say when) when its
     * show wasn't in the list before. Moving on to an episode that was already
     * there after watching one doesn't notify. The first check only records.
     */
    fun check(c: Context) {
        val data = Api.json(c, "/api/upnext")
        val prefs = Api.prefs(c)
        val before = prefs.getString("alert_state", null)?.let { try { JSONObject(it) } catch (e: Exception) { null } }
        val lastAt = prefs.getLong("alert_at", 0)
        val now = System.currentTimeMillis() / 1000
        val state = JSONObject()
        val fresh = ArrayList<JSONObject>()
        for (e in data.list("episodes")) {
            val show = e.optString("show")
            if (show.isEmpty()) continue
            val key = "${e.optInt("season")}:${e.optInt("episode")}"
            state.put(show, key)
            if (before == null) continue
            val old = before.optString(show)
            if (old == key) continue
            val added = e.optLong("added")
            if ((added > 0 && added >= lastAt - 60) || (added <= 0 && old.isEmpty())) fresh.add(e)
        }
        prefs.edit().putString("alert_state", state.toString()).putLong("alert_at", now).apply()
        if (before == null || fresh.isEmpty() || !allowed(c)) return
        val manager = c.getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(NotificationChannel(CHANNEL, "New episodes", NotificationManager.IMPORTANCE_DEFAULT).apply {
            description = "When the next episode of a show you're watching is ready"
        })
        for (e in fresh.take(6)) notify(c, manager, e)
    }

    private fun notify(c: Context, manager: NotificationManager, e: JSONObject) {
        val show = e.optString("show")
        val code = Fmt.ep(e.optInt("season"), e.optInt("episode"))
        val name = e.optString("title")
        val id = 1000 + (show.hashCode() and 0xFFFF)
        val open = Intent(c, MainActivity::class.java)
            .setAction(MainActivity.OPEN_SHOW)
            .putExtra("show", show)
            .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        val tap = PendingIntent.getActivity(c, id, open, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        val n = Notification.Builder(c, CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_tv)
            .setColor(C.ACCENT)
            .setContentTitle("$show: new episode")
            .setContentText(code + (if (name.isEmpty()) "" else " · $name") + " is ready to watch")
            .setContentIntent(tap)
            .setAutoCancel(true)
            .build()
        manager.notify(id, n)
    }
}

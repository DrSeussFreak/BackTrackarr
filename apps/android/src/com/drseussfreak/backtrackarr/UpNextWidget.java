package com.drseussfreak.backtrackarr;

import android.app.PendingIntent;
import android.appwidget.AppWidgetManager;
import android.appwidget.AppWidgetProvider;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.text.SpannableStringBuilder;
import android.text.Spanned;
import android.text.style.ForegroundColorSpan;
import android.text.style.StyleSpan;
import android.webkit.CookieManager;
import android.widget.RemoteViews;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.text.SimpleDateFormat;
import java.util.Date;
import java.util.Locale;

/**
 * A home-screen widget for "Continue watching": the next episodes to watch,
 * sequels and prequels, and what is coming soon. It reads the server's
 * /api/upnext with the sign-in the app already has, so there is nothing to
 * set up. It only reads.
 */
public class UpNextWidget extends AppWidgetProvider {
    private static final int MUTED = 0xFF9A9A93;
    private static final int ACCENT = 0xFFFB923C;

    /** Asks every placed widget to refresh. */
    static void refreshAll(Context context) {
        AppWidgetManager manager = AppWidgetManager.getInstance(context);
        int[] ids = manager.getAppWidgetIds(new ComponentName(context, UpNextWidget.class));
        if (ids.length == 0) return;
        Intent update = new Intent(context, UpNextWidget.class);
        update.setAction(AppWidgetManager.ACTION_APPWIDGET_UPDATE);
        update.putExtra(AppWidgetManager.EXTRA_APPWIDGET_IDS, ids);
        context.sendBroadcast(update);
    }

    @Override
    public void onUpdate(final Context context, final AppWidgetManager manager, final int[] ids) {
        final PendingResult pending = goAsync(); // the fetch must not run on the main thread
        new Thread(new Runnable() {
            @Override
            public void run() {
                try {
                    CharSequence body = load(context);
                    for (int id : ids) manager.updateAppWidget(id, views(context, body));
                } finally {
                    pending.finish();
                }
            }
        }).start();
    }

    private static RemoteViews views(Context context, CharSequence body) {
        RemoteViews views = new RemoteViews(context.getPackageName(), R.layout.widget_upnext);
        views.setTextViewText(R.id.widget_body, body);
        views.setTextViewText(R.id.widget_time, new SimpleDateFormat("HH:mm", Locale.getDefault()).format(new Date()));
        Intent open = new Intent(context, MainActivity.class);
        open.setFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        views.setOnClickPendingIntent(R.id.widget_root,
                PendingIntent.getActivity(context, 0, open, PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE));
        return views;
    }

    /** Fetches the lists and lays them out as text, or says plainly why it can't. */
    private static CharSequence load(Context context) {
        String server = context.getSharedPreferences("backtrackarr", Context.MODE_PRIVATE).getString("server", Defaults.SERVER);
        if (server == null || server.isEmpty()) return "Open BackTrackarr and enter your server's address.";
        while (server.endsWith("/")) server = server.substring(0, server.length() - 1);
        HttpURLConnection conn = null;
        try {
            String cookie = CookieManager.getInstance().getCookie(server);
            conn = (HttpURLConnection) new URL(server + "/api/upnext").openConnection();
            conn.setConnectTimeout(10000);
            conn.setReadTimeout(20000);
            conn.setInstanceFollowRedirects(false); // a redirect means "sign in", not data
            conn.setRequestProperty("Accept", "application/json");
            if (cookie != null) conn.setRequestProperty("Cookie", cookie);
            int code = conn.getResponseCode();
            if (code == 401 || code == 403 || (code >= 300 && code < 400)) return "Open BackTrackarr and sign in.";
            if (code != 200) return "The server answered " + code + ". Tap to open the app.";
            return render(new JSONObject(read(conn.getInputStream())));
        } catch (Exception e) {
            return "Couldn't reach your server. Tap to open the app.";
        } finally {
            if (conn != null) conn.disconnect();
        }
    }

    private static String read(InputStream in) throws Exception {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] buf = new byte[8192];
        int n;
        while ((n = in.read(buf)) > 0 && out.size() < 2 * 1024 * 1024) out.write(buf, 0, n);
        in.close();
        return out.toString("UTF-8");
    }

    static CharSequence render(JSONObject data) {
        SpannableStringBuilder text = new SpannableStringBuilder();
        JSONArray episodes = data.optJSONArray("episodes");
        if (episodes != null && episodes.length() > 0) {
            heading(text, "Next episodes");
            for (int i = 0; i < Math.min(episodes.length(), 4); i++) {
                JSONObject e = episodes.optJSONObject(i);
                if (e == null) continue;
                String line = e.optString("show") + String.format(Locale.US, "  S%02dE%02d", e.optInt("season"), e.optInt("episode"));
                int more = e.optInt("more");
                line(text, line, more > 0 ? "+" + more + " more" : "");
            }
        }
        JSONArray movies = data.optJSONArray("movies");
        if (movies != null && movies.length() > 0) {
            heading(text, "Sequels and prequels");
            for (int i = 0; i < Math.min(movies.length(), 3); i++) {
                JSONObject m = movies.optJSONObject(i);
                if (m != null) line(text, m.optString("title"), m.optString("kind"));
            }
        }
        JSONArray soon = data.optJSONArray("coming_soon");
        if (soon != null && soon.length() > 0) {
            heading(text, "Coming soon");
            SimpleDateFormat day = new SimpleDateFormat("EEE d MMM", Locale.getDefault());
            for (int i = 0; i < Math.min(soon.length(), 4); i++) {
                JSONObject s = soon.optJSONObject(i);
                if (s != null) line(text, s.optString("title"), day.format(new Date(s.optLong("at") * 1000L)));
            }
        }
        if (text.length() == 0) return "You're caught up, and nothing is due soon.";
        return text;
    }

    private static void heading(SpannableStringBuilder text, String title) {
        if (text.length() > 0) text.append("\n");
        int start = text.length();
        text.append(title.toUpperCase(Locale.getDefault())).append("\n");
        text.setSpan(new ForegroundColorSpan(MUTED), start, text.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
        text.setSpan(new android.text.style.RelativeSizeSpan(0.8f), start, text.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
    }

    private static void line(SpannableStringBuilder text, String main, String note) {
        int start = text.length();
        text.append(main);
        text.setSpan(new StyleSpan(android.graphics.Typeface.BOLD), start, text.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
        if (note != null && !note.isEmpty()) {
            int at = text.length();
            text.append("  ").append(note);
            text.setSpan(new ForegroundColorSpan(ACCENT), at, text.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
        }
        text.append("\n");
    }
}

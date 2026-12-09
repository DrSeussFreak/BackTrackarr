package com.drseussfreak.backtrackarr

import android.content.Context
import android.content.SharedPreferences
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.util.LruCache
import android.view.View
import android.webkit.CookieManager
import android.widget.ImageView
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL
import java.net.URLDecoder
import java.net.URLEncoder
import java.util.concurrent.ExecutorService
import java.util.concurrent.Executors

/** A failed call. [code] is the HTTP status, [Api.AUTH] for "sign in" or [Api.NO_SERVER]. */
class ApiError(val code: Int, message: String) : Exception(message)

/**
 * Talks to the user's own BackTrackarr server. It never sees a password: it
 * sends the session cookie the sign-in page left in the WebView's cookie
 * store, as the site itself would.
 */
object Api {
    const val NO_SERVER = -1
    const val AUTH = 401
    const val NETWORK = 0
    const val AGENT = "BackTrackarrApp/2.1"

    val pool: ExecutorService = Executors.newFixedThreadPool(4)
    val main = Handler(Looper.getMainLooper())

    fun prefs(c: Context): SharedPreferences = c.getSharedPreferences("backtrackarr", Context.MODE_PRIVATE)

    fun server(c: Context): String = (prefs(c).getString("server", Defaults.SERVER) ?: "").trimEnd('/')

    /** "?a=b&c=d" from the pairs that have a value. */
    fun query(vararg pairs: Pair<String, String?>): String {
        val parts = pairs.filter { !it.second.isNullOrEmpty() }
            .map { it.first + "=" + URLEncoder.encode(it.second, "UTF-8") }
        return if (parts.isEmpty()) "" else "?" + parts.joinToString("&")
    }

    private fun cookie(server: String): String? =
        try { CookieManager.getInstance().getCookie(server) } catch (e: Exception) { null }

    /** Opens a request and checks the answer. The caller reads and disconnects. */
    private fun open(c: Context, path: String, method: String, form: List<Pair<String, String?>>?, accept: String,
                     redirectOk: Boolean = false): HttpURLConnection {
        val server = server(c)
        if (server.isEmpty()) throw ApiError(NO_SERVER, "Enter your server's address.")
        val conn = (URL(if (path.startsWith("http")) path else server + path).openConnection() as HttpURLConnection)
        try {
            conn.connectTimeout = 10000
            conn.readTimeout = 30000
            conn.instanceFollowRedirects = false // a redirect means "sign in", not data
            conn.requestMethod = method
            conn.setRequestProperty("Accept", accept)
            conn.setRequestProperty("User-Agent", AGENT)
            cookie(server)?.let { conn.setRequestProperty("Cookie", it) }
            if (form != null) {
                val body = form.filter { it.second != null }
                    .map { it.first + "=" + URLEncoder.encode(it.second, "UTF-8") }.joinToString("&").toByteArray()
                conn.doOutput = true
                conn.setRequestProperty("Content-Type", "application/x-www-form-urlencoded")
                conn.setFixedLengthStreamingMode(body.size)
                conn.outputStream.use { it.write(body) }
            }
            val code = try { conn.responseCode } catch (e: java.io.IOException) {
                throw ApiError(NETWORK, "Can't reach your BackTrackarr server. Check your connection and the server address.")
            }
            keepCookies(server, conn)
            val to = conn.getHeaderField("Location") ?: ""
            val toLogin = to.startsWith("/login") || to.contains("://") && Uri.parse(to).path?.startsWith("/login") == true
            if (code == 401 || (code in 300..399 && (!redirectOk || toLogin))) throw ApiError(AUTH, "Sign in to continue.")
            if (code in 300..399) return conn // a site button that worked: back to its page, with a message
            if (code in 502..504) throw ApiError(code, "Your BackTrackarr server is restarting or offline. Try again in a moment.")
            if (code !in 200..299) {
                val msg = try {
                    JSONObject(read(conn.errorStream, 64 * 1024).toString(Charsets.UTF_8)).optString("error")
                } catch (e: Exception) { "" }
                if (code == 404 && msg.isEmpty()) {
                    throw ApiError(code, "Your BackTrackarr server needs updating to use this app. Update it, then try again.")
                }
                throw ApiError(code, msg.ifEmpty { "The server answered $code." })
            }
            return conn
        } catch (e: Exception) {
            conn.disconnect()
            throw e
        }
    }

    /** The session cookie slides forward as it is used; keep the renewed one. */
    private fun keepCookies(server: String, conn: HttpURLConnection) {
        try {
            val jar = CookieManager.getInstance()
            for ((k, v) in conn.headerFields) {
                // The site's one-time "flash" message is read by action(), not left for the next page.
                if (k != null && k.equals("Set-Cookie", ignoreCase = true)) v.filter { !it.startsWith("flash=") }.forEach { jar.setCookie(server, it) }
            }
        } catch (e: Exception) {
            // the request itself still worked
        }
    }

    fun json(c: Context, path: String): JSONObject = send(c, path, "GET", null)

    /** Where a site address sends you (its redirect's path and query), or the address itself. Used for /find. */
    fun resolve(c: Context, path: String): String {
        val conn = open(c, path, "GET", null, "application/json", redirectOk = true)
        try {
            val to = conn.getHeaderField("Location") ?: return path
            val u = Uri.parse(to)
            return (u.encodedPath ?: "/") + (u.encodedQuery?.let { "?$it" } ?: "")
        } finally {
            conn.disconnect()
        }
    }

    fun post(c: Context, path: String, form: Map<String, String?>): JSONObject = send(c, path, "POST", form)

    private fun send(c: Context, path: String, method: String, form: Map<String, String?>?): JSONObject {
        val conn = open(c, path, method, form?.toList(), "application/json")
        try {
            val text = read(conn.inputStream, 8 * 1024 * 1024).toString(Charsets.UTF_8)
            return if (text.isBlank()) JSONObject() else JSONObject(text)
        } catch (e: org.json.JSONException) {
            throw ApiError(NETWORK, "The server's answer wasn't understood. Is this your BackTrackarr address?")
        } catch (e: java.io.IOException) {
            throw ApiError(NETWORK, "The connection to your server dropped. Try again.")
        } finally {
            conn.disconnect()
        }
    }

    /**
     * Presses one of the site's own buttons (watchlist, check-in, lists, For you).
     * A current server answers {"ok":true,"message":…} when asked for JSON; an
     * older one redirects with the message in a "flash" cookie, read here too.
     * Returns the message ("" when there is none).
     */
    fun action(c: Context, path: String, form: Map<String, String?>): String = action(c, path, form.toList())

    /** As above, for forms that repeat a field (ticked boxes: src=…&src=…). */
    fun action(c: Context, path: String, form: List<Pair<String, String?>>): String = reply(c, path, form).optString("message")

    /**
     * The whole answer to one of the site's buttons, for those that say more
     * than a message (a new list's "id", a calendar link's "url"). An older
     * server's redirect becomes {"message": its flash}, with nothing else.
     */
    fun reply(c: Context, path: String, form: List<Pair<String, String?>>): JSONObject {
        val conn = open(c, path, "POST", form, "application/json", redirectOk = true)
        try {
            if (conn.responseCode in 300..399) return JSONObject().put("message", flashOf(conn))
            val text = try { read(conn.inputStream, 1024 * 1024).toString(Charsets.UTF_8) } catch (e: java.io.IOException) { "" }
            val j = try { JSONObject(text) } catch (e: org.json.JSONException) { return JSONObject().put("message", "") }
            val msg = j.optString("message").ifEmpty { j.optString("error") }
            if (j.has("ok") && !j.optBoolean("ok")) throw ApiError(400, msg.ifEmpty { "That didn't work. Try again." })
            return j.put("message", msg)
        } finally {
            conn.disconnect()
        }
    }

    private fun flashOf(conn: HttpURLConnection): String {
        for ((k, v) in conn.headerFields) {
            if (k == null || !k.equals("Set-Cookie", ignoreCase = true)) continue
            for (h in v) {
                if (!h.startsWith("flash=")) continue
                val raw = h.removePrefix("flash=").substringBefore(';').removePrefix("e:")
                return try { URLDecoder.decode(raw, "UTF-8") } catch (e: Exception) { "" }
            }
        }
        return ""
    }

    /** The site's messages for a button that ran but didn't do its job start like this. */
    fun failed(msg: String): Boolean = msg.startsWith("Couldn't") || msg.startsWith("Could not") || msg.startsWith("Choose ") || msg.startsWith("Tick ")

    /**
     * A website page's own data ("page JSON"): the page is asked for JSON and
     * a current server answers {"page":…, fields…}. An older server sends the
     * HTML instead, kept in [Page.html] so callers can fall back without a
     * second request. A page with no app view (406) gives neither.
     */
    class Page(val json: JSONObject?, val html: String)

    fun page(c: Context, path: String): Page {
        val conn = try { open(c, path, "GET", null, "application/json") } catch (e: ApiError) {
            if (e.code == 406) return Page(null, "")
            throw e
        }
        try {
            val text = read(conn.inputStream, 16 * 1024 * 1024).toString(Charsets.UTF_8)
            val type = conn.contentType ?: ""
            if (type.contains("json") || text.trimStart().startsWith("{")) {
                val j = try { JSONObject(text) } catch (e: org.json.JSONException) { null }
                if (j != null && j.has("page")) return Page(j, "")
            }
            return Page(null, text)
        } catch (e: java.io.IOException) {
            throw ApiError(NETWORK, "The connection to your server dropped. Try again.")
        } finally {
            conn.disconnect()
        }
    }

    /** A website page as HTML, for the few values no JSON answer carries yet. */
    fun html(c: Context, path: String): String {
        val conn = open(c, path, "GET", null, "text/html")
        try {
            return read(conn.inputStream, 8 * 1024 * 1024).toString(Charsets.UTF_8)
        } catch (e: java.io.IOException) {
            throw ApiError(NETWORK, "The connection to your server dropped. Try again.")
        } finally {
            conn.disconnect()
        }
    }

    fun bytes(c: Context, path: String, max: Int): ByteArray {
        val conn = open(c, path, "GET", null, "image/*")
        try {
            return read(conn.inputStream, max)
        } finally {
            conn.disconnect()
        }
    }

    fun read(stream: InputStream?, max: Int): ByteArray {
        if (stream == null) return ByteArray(0)
        stream.use { input ->
            val out = ByteArrayOutputStream()
            val buf = ByteArray(8192)
            while (out.size() < max) {
                val n = input.read(buf)
                if (n <= 0) break
                out.write(buf, 0, n)
            }
            return out.toByteArray()
        }
    }

    /** Runs [work] off the main thread and hands the result back on it. */
    fun <T> async(work: () -> T, ok: (T) -> Unit, fail: (Exception) -> Unit) {
        pool.execute {
            try {
                val result = work()
                main.post { ok(result) }
            } catch (e: Exception) {
                main.post { fail(e) }
            }
        }
    }
}

/** Posters and photos: site paths such as /art/plex/123 that need the session cookie. */
object Images {
    private val cache = object : LruCache<String, Bitmap>((Runtime.getRuntime().maxMemory() / 1024 / 8).toInt()) {
        override fun sizeOf(key: String, value: Bitmap) = value.byteCount / 1024
    }

    fun load(c: Context, path: String, into: ImageView, widthPx: Int) {
        into.tag = path
        cache.get(path)?.let {
            into.setImageBitmap(it)
            return
        }
        Api.async({ decode(Api.bytes(c, path, 12 * 1024 * 1024), widthPx) }, { bmp ->
            if (bmp != null) cache.put(path, bmp)
            if (into.tag == path) {
                if (bmp != null) into.setImageBitmap(bmp) else into.visibility = View.GONE
            }
        }, { if (into.tag == path) into.visibility = View.GONE })
    }

    private fun decode(data: ByteArray, widthPx: Int): Bitmap? {
        if (data.isEmpty()) return null
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(data, 0, data.size, bounds)
        var sample = 1
        while (bounds.outWidth / (sample * 2) >= widthPx) sample *= 2
        return BitmapFactory.decodeByteArray(data, 0, data.size, BitmapFactory.Options().apply { inSampleSize = sample })
    }
}

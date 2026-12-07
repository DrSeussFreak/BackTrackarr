package com.drseussfreak.backtrackarr

import android.content.Context
import android.content.SharedPreferences
import android.graphics.Bitmap
import android.graphics.BitmapFactory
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
    const val AGENT = "BackTrackarrApp/2.0"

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
    private fun open(c: Context, path: String, method: String, form: Map<String, String?>?, accept: String): HttpURLConnection {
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
                val body = form.filter { it.value != null }
                    .map { it.key + "=" + URLEncoder.encode(it.value, "UTF-8") }.joinToString("&").toByteArray()
                conn.doOutput = true
                conn.setRequestProperty("Content-Type", "application/x-www-form-urlencoded")
                conn.setFixedLengthStreamingMode(body.size)
                conn.outputStream.use { it.write(body) }
            }
            val code = try { conn.responseCode } catch (e: java.io.IOException) {
                throw ApiError(NETWORK, "Can't reach your BackTrackarr server. Check your connection and the server address.")
            }
            keepCookies(server, conn)
            if (code == 401 || code in 300..399) throw ApiError(AUTH, "Sign in to continue.")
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
                if (k != null && k.equals("Set-Cookie", ignoreCase = true)) v.forEach { jar.setCookie(server, it) }
            }
        } catch (e: Exception) {
            // the request itself still worked
        }
    }

    fun json(c: Context, path: String): JSONObject = send(c, path, "GET", null)

    fun post(c: Context, path: String, form: Map<String, String?>): JSONObject = send(c, path, "POST", form)

    private fun send(c: Context, path: String, method: String, form: Map<String, String?>?): JSONObject {
        val conn = open(c, path, method, form, "application/json")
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

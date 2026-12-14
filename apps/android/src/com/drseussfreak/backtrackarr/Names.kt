package com.drseussfreak.backtrackarr

import android.content.Context
import org.json.JSONArray
import org.json.JSONObject

/**
 * The names chosen on Settings, People ("Name to show"), kept from /api/me so
 * every screen and the widgets show them, even for people who aren't in the
 * list of people (someone hidden, a playlist owner). The person's own name
 * stays what is sent to the server.
 */
object Names {
    private const val KEY = "shown_names"
    @Volatile private var cache: Map<String, String>? = null

    fun save(c: Context, arr: JSONArray?) {
        val m = HashMap<String, String>()
        if (arr != null) for (i in 0 until arr.length()) {
            val o = arr.optJSONObject(i) ?: continue
            val name = o.optString("name").lowercase()
            val shown = o.optString("display")
            if (name.isNotEmpty() && shown.isNotEmpty()) m[name] = shown
        }
        cache = m
        Api.prefs(c).edit().putString(KEY, JSONObject(m as Map<*, *>).toString()).apply()
    }

    /** The name to show for [name]: the chosen one, or the name itself. */
    fun shown(c: Context, name: String): String {
        if (name.isEmpty()) return name
        return load(c)[name.lowercase()] ?: name
    }

    private fun load(c: Context): Map<String, String> {
        cache?.let { return it }
        val m = HashMap<String, String>()
        runCatching {
            val o = JSONObject(Api.prefs(c).getString(KEY, null) ?: "{}")
            for (k in o.keys()) m[k] = o.optString(k)
        }
        cache = m
        return m
    }
}

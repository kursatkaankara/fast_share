package com.kursatkaankara.fastshare

import org.json.JSONObject

data class Peer(val name: String, val platform: String)

/** A device paired over Bluetooth. */
data class PairedDevice(val id: String, val name: String, val platform: String, val added: Long, val lastSeen: Long)

data class UiState(
    val status: String = "idle",
    val code: String = "",
    val role: String = "",
    val detail: String = "",
    val reconnecting: Boolean = false,
    val peer: Peer? = null,
    val via: String = "",
    val remote: String = "",
    val deviceName: String = "",
    val internet: Boolean = true,
    /** "network" or "bluetooth". */
    val transport: String = "network",
    /** Adapter state in Bluetooth mode: on, off, unauthorized, unsupported, starting. */
    val bluetooth: String = "",
    val btSupported: Boolean = false,
    val paired: List<PairedDevice> = emptyList(),
) {
    val connected get() = status == "connected"
    val searching get() = status == "searching"
    val idle get() = status == "idle"
    val bluetoothMode get() = transport == "bluetooth"

    companion object {
        fun parse(o: JSONObject): UiState {
            val p = o.optJSONObject("peer")
            val pairedJson = o.optJSONArray("paired")
            val paired = (0 until (pairedJson?.length() ?: 0)).mapNotNull { i ->
                pairedJson?.optJSONObject(i)?.let {
                    PairedDevice(
                        id = it.optString("id"),
                        name = it.optString("name"),
                        platform = it.optString("platform"),
                        added = it.optLong("added"),
                        lastSeen = it.optLong("lastSeen"),
                    )
                }
            }
            return UiState(
                status = o.optString("status", "idle"),
                code = o.optString("code"),
                role = o.optString("role"),
                detail = o.optString("detail"),
                reconnecting = o.optBoolean("reconnecting"),
                peer = p?.let { Peer(it.optString("name"), it.optString("platform")) },
                via = o.optString("via"),
                remote = o.optString("remote"),
                deviceName = o.optString("deviceName"),
                internet = o.optBoolean("internet", true),
                transport = o.optString("transport", "network"),
                bluetooth = o.optString("bluetooth"),
                btSupported = o.optBoolean("btSupported"),
                paired = paired,
            )
        }
    }
}

data class TextItem(val id: String, val dir: String, val text: String, val time: Long)

data class TransferItem(
    val id: String,
    val dir: String,
    val name: String,
    val rel: String,
    val size: Long,
    val done: Long,
    val speed: Double,
    val status: String,
    val error: String,
    val path: String,
    val time: Long,
) {
    val active get() = status == "active"

    companion object {
        fun parse(o: JSONObject) = TransferItem(
            id = o.optString("id"),
            dir = o.optString("dir"),
            name = o.optString("name"),
            rel = o.optString("rel"),
            size = o.optLong("size", -1),
            done = o.optLong("done"),
            speed = o.optDouble("speed", 0.0),
            status = o.optString("status"),
            error = o.optString("error"),
            path = o.optString("path"),
            time = o.optLong("time"),
        )
    }
}

/** One entry of the activity list: either a text message or a file transfer. */
data class Item(val key: String, val time: Long, val text: TextItem? = null, val transfer: TransferItem? = null)

fun formatCode(c: String): String = if (c.length == 6) c.substring(0, 3) + " " + c.substring(3) else c

fun formatBytes(n: Long): String {
    if (n < 0) return "?"
    val units = arrayOf("B", "KB", "MB", "GB", "TB")
    var v = n.toDouble()
    var i = 0
    while (v >= 1024 && i < units.size - 1) {
        v /= 1024; i++
    }
    return if (i == 0) "$n B" else String.format(java.util.Locale.forLanguageTag("tr"), "%.1f %s", v, units[i])
}

fun formatEta(sec: Double): String {
    if (sec.isNaN() || sec.isInfinite() || sec <= 0) return ""
    val s = sec.toLong() + 1
    return when {
        s < 60 -> "$s sn"
        s < 3600 -> "${s / 60} dk ${s % 60} sn"
        else -> "${s / 3600} sa ${(s % 3600) / 60} dk"
    }
}

fun platformLabel(p: String) = when (p) {
    "android" -> "Android"
    "windows" -> "Windows"
    "macos" -> "macOS"
    "linux" -> "Linux"
    else -> p
}

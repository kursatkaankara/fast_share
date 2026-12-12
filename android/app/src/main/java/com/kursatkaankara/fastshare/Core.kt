package com.kursatkaankara.fastshare

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.SharedPreferences
import android.net.Uri
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.util.Log
import fastcore.Engine
import fastcore.Fastcore
import fastcore.Platform
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import org.json.JSONObject
import java.net.Inet4Address
import java.net.NetworkInterface

/**
 * Process wide bridge between the Go engine and the UI. The engine calls the
 * [Platform] methods from its own threads; state is published through flows.
 */
object Core : Platform {
    private const val TAG = "FastShare"

    private lateinit var app: Context
    private lateinit var prefs: SharedPreferences
    private var engine: Engine? = null
    private var ble: BleDriver? = null
    private val main = Handler(Looper.getMainLooper())
    private val io = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    private val _state = MutableStateFlow(UiState())
    val state: StateFlow<UiState> = _state

    private val _items = MutableStateFlow<List<Item>>(emptyList())
    val items: StateFlow<List<Item>> = _items
    private val itemMap = LinkedHashMap<String, Item>()

    private val _queue = MutableStateFlow(0)
    val queue: StateFlow<Int> = _queue

    private val _pendingShares = MutableStateFlow<List<Uri>>(emptyList())
    val pendingShares: StateFlow<List<Uri>> = _pendingShares

    private val _messages = MutableSharedFlow<String>(extraBufferCapacity = 32)
    val messages: SharedFlow<String> = _messages

    /** Text to put into the text box (e.g. shared from another app). */
    val draft = MutableStateFlow("")

    var autoCopy: Boolean
        get() = prefs.getBoolean("autoCopy", true)
        set(v) = prefs.edit().putBoolean("autoCopy", v).apply()

    var initError: String? = null
        private set

    fun init(ctx: Context) {
        if (::app.isInitialized) return
        app = ctx.applicationContext
        prefs = app.getSharedPreferences("fastshare", Context.MODE_PRIVATE)
        val name = prefs.getString("deviceName", null)?.takeIf { it.isNotBlank() } ?: defaultDeviceName()
        val internet = prefs.getBoolean("internet", true)
        val transport = prefs.getString("transport", null)?.takeIf { it == "bluetooth" } ?: "network"
        try {
            val bt = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q && BtSupport.supported(app)) BleDriver(app) else null
            ble = bt
            val e = Fastcore.newEngine(this, bt, name, app.filesDir.absolutePath, internet, transport)
            engine = e
            _state.value = UiState.parse(JSONObject(e.stateJSON()))
        } catch (t: Throwable) {
            Log.e(TAG, "engine start failed", t)
            initError = t.message ?: t.toString()
        }
    }

    private fun defaultDeviceName(): String {
        val m = Build.MODEL ?: "Android"
        val b = Build.MANUFACTURER ?: ""
        return if (m.startsWith(b, ignoreCase = true)) m else "${b.replaceFirstChar { it.uppercase() }} $m"
    }

    fun message(msg: String) {
        _messages.tryEmit(msg)
    }

    // ---- actions ---------------------------------------------------------

    fun generate() {
        io.launch {
            runCatching { engine?.generateCode() }.onFailure { message(it.message ?: "Hata") }
        }
    }

    fun join(code: String) {
        io.launch {
            runCatching { engine?.join(code) }.onFailure { message(it.message ?: "Hata") }
        }
    }

    fun stop() {
        io.launch { engine?.stop() }
    }

    fun sendText(text: String, onSent: () -> Unit = {}) {
        if (text.isBlank()) return
        io.launch {
            runCatching { engine?.sendText(text) }
                .onSuccess { main.post(onSent) }
                .onFailure { message(it.message ?: "Gönderilemedi") }
        }
    }

    /** Sends documents now, or keeps them until a connection exists. */
    fun sendUris(uris: List<Uri>) {
        if (uris.isEmpty()) return
        val st = _state.value
        if (st.idle) {
            _pendingShares.update { it + uris }
            message("${uris.size} dosya, bağlantı kurulunca gönderilecek")
            return
        }
        io.launch {
            for (uri in uris) {
                try {
                    val (name, size) = Storage.describe(app, uri)
                    val pfd = app.contentResolver.openFileDescriptor(uri, "r")
                    if (pfd == null) {
                        message("$name açılamadı")
                        continue
                    }
                    engine?.sendFile(pfd.detachFd().toLong(), name, size)
                } catch (t: Throwable) {
                    message("Dosya açılamadı: ${t.message}")
                }
            }
        }
    }

    fun clearPending() {
        _pendingShares.value = emptyList()
    }

    fun cancel(id: String) {
        io.launch { engine?.cancelTransfer(id) }
    }

    fun setDeviceName(name: String) {
        val n = name.trim()
        if (n.isEmpty()) return
        prefs.edit().putString("deviceName", n).apply()
        io.launch { engine?.setDeviceName(n) }
    }

    fun setInternet(on: Boolean) {
        prefs.edit().putBoolean("internet", on).apply()
        io.launch { engine?.setInternet(on) }
    }

    /** Selects "network" or "bluetooth"; the choice is kept until changed. */
    fun setTransport(t: String) {
        prefs.edit().putString("transport", t).apply()
        io.launch {
            runCatching { engine?.setTransport(t) }.onFailure { message(it.message ?: "Hata") }
        }
    }

    fun connectPaired() {
        io.launch {
            runCatching { engine?.connectPaired() }.onFailure { message(it.message ?: "Hata") }
        }
    }

    fun forgetDevice(id: String) {
        io.launch { engine?.forgetDevice(id) }
    }

    /** Re-checks Bluetooth permissions and the adapter state. */
    fun refreshBluetooth() {
        ble?.refresh()
    }

    fun clearHistory() {
        synchronized(itemMap) {
            itemMap.entries.removeAll { it.value.transfer?.active != true }
            publishItems()
        }
    }

    fun copyToClipboard(text: String, label: String = "FastShare") {
        main.post {
            val cm = app.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
            cm.setPrimaryClip(ClipData.newPlainText(label, text))
        }
    }

    // ---- Platform (called by Go) ------------------------------------------

    override fun onEvent(eventJSON: String) {
        val ev = try {
            JSONObject(eventJSON)
        } catch (ignored: Exception) {
            return
        }
        when (ev.optString("type")) {
            "state" -> ev.optJSONObject("state")?.let { onState(UiState.parse(it)) }
            "text" -> ev.optJSONObject("text")?.let { t ->
                val item = TextItem(t.optString("id"), t.optString("dir"), t.optString("text"), t.optLong("time"))
                putItem(Item("text:${item.id}", item.time, text = item))
                if (item.dir == "in") {
                    if (autoCopy) copyToClipboard(item.text)
                    Notifier.incomingText(app, item.text)
                }
            }
            "transfer" -> ev.optJSONObject("transfer")?.let { t ->
                val tr = TransferItem.parse(t)
                val prev = synchronized(itemMap) { itemMap["transfer:${tr.id}"]?.transfer }
                putItem(Item("transfer:${tr.id}", tr.time, transfer = tr))
                if (tr.dir == "in" && tr.status == "done" && prev?.status != "done") {
                    Notifier.incomingFile(app, tr)
                }
                main.post { ConnectionService.refresh(app) }
            }
            "queue" -> _queue.value = ev.optInt("queue")
            "notice" -> ev.optJSONObject("notice")?.let { message(it.optString("message")) }
        }
    }

    private fun onState(s: UiState) {
        val prev = _state.value
        _state.value = s
        main.post {
            if (s.idle) ConnectionService.stop(app) else ConnectionService.start(app)
        }
        if (!prev.connected && s.connected) {
            message("Bağlandı: ${s.peer?.name ?: ""}")
        }
        if (!s.idle && _pendingShares.value.isNotEmpty()) {
            val p = _pendingShares.value
            _pendingShares.value = emptyList()
            sendUris(p)
        }
    }

    private fun putItem(item: Item) {
        synchronized(itemMap) {
            itemMap[item.key] = item
            while (itemMap.size > 300) {
                val first = itemMap.keys.first()
                itemMap.remove(first)
            }
            publishItems()
        }
    }

    private fun publishItems() {
        _items.value = itemMap.values.sortedByDescending { it.time }
    }

    override fun openOutput(handle: String, name: String, relPath: String, size: Long): Long =
        Storage.openOutput(app, handle, name, relPath)

    override fun finishOutput(handle: String, ok: Boolean): String = Storage.finishOutput(app, handle, ok)

    override fun localAddresses(): String = try {
        NetworkInterface.getNetworkInterfaces()?.toList().orEmpty()
            .filter { runCatching { it.isUp && !it.isLoopback }.getOrDefault(false) }
            .flatMap { it.interfaceAddresses }
            .filter { it.address is Inet4Address }
            .joinToString(" ") { "${it.address.hostAddress}/${it.networkPrefixLength}" }
    } catch (ignored: Exception) {
        ""
    }
}

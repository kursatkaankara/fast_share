package com.kursatkaankara.fastshare

import android.Manifest
import android.annotation.SuppressLint
import android.bluetooth.BluetoothAdapter
import android.bluetooth.BluetoothDevice
import android.bluetooth.BluetoothGatt
import android.bluetooth.BluetoothGattCallback
import android.bluetooth.BluetoothGattCharacteristic
import android.bluetooth.BluetoothGattServer
import android.bluetooth.BluetoothGattServerCallback
import android.bluetooth.BluetoothGattService
import android.bluetooth.BluetoothManager
import android.bluetooth.BluetoothProfile
import android.bluetooth.BluetoothServerSocket
import android.bluetooth.BluetoothSocket
import android.bluetooth.le.AdvertiseCallback
import android.bluetooth.le.AdvertiseData
import android.bluetooth.le.AdvertiseSettings
import android.bluetooth.le.ScanCallback
import android.bluetooth.le.ScanFilter
import android.bluetooth.le.ScanResult
import android.bluetooth.le.ScanSettings
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.location.LocationManager
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.os.ParcelFileDescriptor
import android.os.ParcelUuid
import android.os.SystemClock
import android.system.Os
import android.system.OsConstants
import android.util.Log
import androidx.annotation.RequiresApi
import androidx.core.content.ContextCompat
import fastcore.Bluetooth
import fastcore.BluetoothHost
import java.io.FileInputStream
import java.io.FileOutputStream
import java.io.IOException
import java.io.InputStream
import java.io.OutputStream
import java.util.UUID

/** What the device offers for Bluetooth mode, usable on every Android version. */
object BtSupport {
    /** L2CAP channels, which carry the data, need Android 10. */
    fun supported(ctx: Context): Boolean =
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q &&
            ctx.packageManager.hasSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE)

    /** Runtime permissions Bluetooth mode needs. */
    fun permissions(): Array<String> =
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            arrayOf(
                Manifest.permission.BLUETOOTH_SCAN,
                Manifest.permission.BLUETOOTH_ADVERTISE,
                Manifest.permission.BLUETOOTH_CONNECT,
            )
        } else {
            // Android 10 and 11 deliver Bluetooth LE scan results only to
            // apps with the location permission.
            arrayOf(Manifest.permission.ACCESS_FINE_LOCATION)
        }

    fun hasPermissions(ctx: Context): Boolean = permissions().all {
        ContextCompat.checkSelfPermission(ctx, it) == PackageManager.PERMISSION_GRANTED
    }

    /** Android 10 and 11 find no Bluetooth LE device while Location is off. */
    fun locationNeededButOff(ctx: Context): Boolean {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S || Build.VERSION.SDK_INT < Build.VERSION_CODES.P) return false
        val lm = ctx.getSystemService(LocationManager::class.java) ?: return false
        return !lm.isLocationEnabled
    }
}

/**
 * Bluetooth LE driver of the engine (fastcore.Bluetooth). A GATT service
 * with one readable characteristic makes the device findable; it holds the
 * PSM of our L2CAP channel followed by the engine's discovery info. The data
 * flows over an insecure L2CAP channel: TLS and the pairing secret protect
 * it, so Android's own Bluetooth pairing is not needed.
 *
 * Each L2CAP channel is bridged to a local socket pair; the engine gets one
 * end as a file descriptor.
 */
@RequiresApi(Build.VERSION_CODES.Q)
@SuppressLint("MissingPermission")
class BleDriver(context: Context) : Bluetooth {
    companion object {
        private const val TAG = "FastShareBLE"
        private val SERVICE: UUID = UUID.fromString("7b47f33b-e564-44b2-aff7-cfad8e915b9e")
        private val INFO: UUID = UUID.fromString("7b47f33c-e564-44b2-aff7-cfad8e915b9e")

        /** Minimum time between two connection attempts to one device. */
        private const val RETRY_MS = 5_000L

        /** A GATT exchange that takes longer than this is given up. */
        private const val GATT_TIMEOUT_MS = 20_000L

        /** Retry after a failure to open the GATT service or L2CAP server. */
        private const val OPEN_RETRY_MS = 3_000L

        private const val POLL_MS = 5_000L
    }

    private val ctx = context.applicationContext
    private val thread = HandlerThread("fastshare-ble").apply { start() }
    private val h = Handler(thread.looper)
    private val manager: BluetoothManager? = ctx.getSystemService(BluetoothManager::class.java)
    private val adapter: BluetoothAdapter? get() = manager?.adapter

    // Read from other threads.
    @Volatile private var host: BluetoothHost? = null
    @Volatile private var gattServer: BluetoothGattServer? = null
    @Volatile private var infoValue: ByteArray? = null

    // Handler thread only.
    private var started = false
    private var receiverOn = false
    private var ready = false
    private var adv: ByteArray? = null
    private var scan = false
    private var l2cap: BluetoothServerSocket? = null
    private var psm = 0
    private var advertising = false
    private var advMode = -1
    private var scanning = false
    private var openPending = false
    private val lastTry = HashMap<String, Long>()
    private val gatts = HashMap<String, BluetoothGatt>()

    private val bridges = HashSet<Bridge>()

    // ---- fastcore.Bluetooth (called by Go) -------------------------------

    override fun start(host: BluetoothHost) {
        h.post {
            this.host = host
            started = true
            if (!receiverOn) {
                receiverOn = try {
                    // Only a system broadcast: no export flag needed.
                    ctx.registerReceiver(stateReceiver, IntentFilter(BluetoothAdapter.ACTION_STATE_CHANGED), null, h)
                    true
                } catch (e: Exception) {
                    Log.w(TAG, "state receiver: $e")
                    h.postDelayed(poll, POLL_MS)
                    false
                }
            }
            refreshState()
        }
    }

    override fun update(adv: ByteArray?, scan: Boolean) {
        // Copy now: the array may not outlive this call.
        val a = adv?.takeIf { it.isNotEmpty() }?.copyOf()
        h.post {
            this.adv = a
            this.scan = scan
            apply()
        }
    }

    override fun stop() {
        h.post {
            started = false
            host = null
            h.removeCallbacks(poll)
            if (receiverOn) {
                runCatching { ctx.unregisterReceiver(stateReceiver) }
                receiverOn = false
            }
            closeAll()
            val open = synchronized(bridges) { bridges.toList() }
            open.forEach { it.close() }
        }
    }

    /** Re-checks permissions and the adapter, e.g. after the user granted a permission. */
    fun refresh() {
        h.post { refreshState() }
    }

    // ---- adapter state -----------------------------------------------------

    private val stateReceiver = object : BroadcastReceiver() {
        override fun onReceive(c: Context?, i: Intent?) {
            // Registered with our handler: runs on the handler thread.
            refreshState()
        }
    }

    /** Used only when the state broadcast cannot be received. */
    private val poll = object : Runnable {
        override fun run() {
            if (!started || receiverOn) return
            refreshState()
            h.postDelayed(this, POLL_MS)
        }
    }

    private fun report(state: String) {
        runCatching { host?.state(state) }
    }

    private fun refreshState() {
        if (!started) return
        val a = adapter
        when {
            a == null -> {
                closeAll()
                report("unsupported")
            }
            !BtSupport.hasPermissions(ctx) -> {
                closeAll()
                report("unauthorized")
            }
            a.state != BluetoothAdapter.STATE_ON -> {
                closeAll()
                report("off")
            }
            else -> {
                if (!ready) open()
                if (ready) {
                    report("on")
                    apply()
                } else {
                    report("starting")
                }
            }
        }
    }

    /** Opens the L2CAP server and the GATT service. */
    private fun open() {
        val a = adapter ?: return
        val m = manager ?: return
        val server = try {
            a.listenUsingInsecureL2capChannel()
        } catch (e: Exception) {
            Log.w(TAG, "l2cap listen: $e")
            retryOpen()
            return
        }
        val gs = try {
            m.openGattServer(ctx, gattServerCallback)
        } catch (e: Exception) {
            Log.w(TAG, "gatt server: $e")
            null
        }
        if (gs == null) {
            runCatching { server.close() }
            retryOpen()
            return
        }
        val svc = BluetoothGattService(SERVICE, BluetoothGattService.SERVICE_TYPE_PRIMARY)
        svc.addCharacteristic(
            BluetoothGattCharacteristic(
                INFO,
                BluetoothGattCharacteristic.PROPERTY_READ,
                BluetoothGattCharacteristic.PERMISSION_READ,
            ),
        )
        if (!gs.addService(svc)) {
            runCatching { gs.close() }
            runCatching { server.close() }
            retryOpen()
            return
        }
        l2cap = server
        psm = server.psm
        gattServer = gs
        ready = true
        Thread({ acceptLoop(server) }, "fastshare-l2cap-accept").start()
    }

    private fun retryOpen() {
        if (openPending) return
        openPending = true
        h.postDelayed({
            openPending = false
            refreshState()
        }, OPEN_RETRY_MS)
    }

    private fun closeAll() {
        stopScan()
        stopAdvertising()
        for (g in gatts.values) {
            runCatching { g.disconnect() }
            runCatching { g.close() }
        }
        gatts.clear()
        gattServer?.let { gs ->
            runCatching { gs.clearServices() }
            runCatching { gs.close() }
        }
        gattServer = null
        infoValue = null
        l2cap?.let { runCatching { it.close() } }
        l2cap = null
        psm = 0
        ready = false
    }

    /** Applies the wanted advertising and scanning. */
    private fun apply() {
        if (!ready) return
        val a = adv
        infoValue = if (a != null && psm in 1..0xffff) {
            byteArrayOf((psm shr 8).toByte(), psm.toByte()) + a
        } else {
            null
        }
        val mode = if (scan) AdvertiseSettings.ADVERTISE_MODE_LOW_LATENCY else AdvertiseSettings.ADVERTISE_MODE_BALANCED
        if (infoValue == null || (advertising && advMode != mode)) stopAdvertising()
        if (infoValue != null && !advertising) startAdvertising(mode)
        if (scan && !scanning) startScan()
        if (!scan && scanning) stopScan()
    }

    // ---- advertising (peripheral) -----------------------------------------

    private val advCallback = object : AdvertiseCallback() {
        override fun onStartFailure(errorCode: Int) {
            Log.w(TAG, "advertise failed: $errorCode")
            if (errorCode != AdvertiseCallback.ADVERTISE_FAILED_ALREADY_STARTED) h.post { advertising = false }
        }
    }

    private fun startAdvertising(mode: Int) {
        // Some phones cannot advertise; they still find and connect to others.
        val le = adapter?.bluetoothLeAdvertiser ?: return
        val settings = AdvertiseSettings.Builder()
            .setAdvertiseMode(mode)
            .setTxPowerLevel(AdvertiseSettings.ADVERTISE_TX_POWER_MEDIUM)
            .setConnectable(true)
            .setTimeout(0)
            .build()
        val data = AdvertiseData.Builder()
            .addServiceUuid(ParcelUuid(SERVICE))
            .setIncludeDeviceName(false)
            .setIncludeTxPowerLevel(false)
            .build()
        try {
            le.startAdvertising(settings, data, advCallback)
            advertising = true
            advMode = mode
        } catch (e: Exception) {
            Log.w(TAG, "advertise: $e")
        }
    }

    private fun stopAdvertising() {
        if (!advertising) return
        advertising = false
        runCatching { adapter?.bluetoothLeAdvertiser?.stopAdvertising(advCallback) }
    }

    private val gattServerCallback = object : BluetoothGattServerCallback() {
        override fun onCharacteristicReadRequest(
            device: BluetoothDevice,
            requestId: Int,
            offset: Int,
            characteristic: BluetoothGattCharacteristic,
        ) {
            val gs = gattServer ?: return
            val v = infoValue
            when {
                characteristic.uuid != INFO || v == null ->
                    gs.sendResponse(device, requestId, BluetoothGatt.GATT_READ_NOT_PERMITTED, offset, null)
                offset > v.size ->
                    gs.sendResponse(device, requestId, BluetoothGatt.GATT_INVALID_OFFSET, offset, null)
                else ->
                    // Long values are read in parts; the stack trims each to the MTU.
                    gs.sendResponse(device, requestId, BluetoothGatt.GATT_SUCCESS, offset, v.copyOfRange(offset, v.size))
            }
        }
    }

    // ---- scanning and connecting (central) --------------------------------

    private val scanCallback = object : ScanCallback() {
        override fun onScanResult(callbackType: Int, result: ScanResult) {
            val d = result.device
            h.post { found(d) }
        }

        override fun onBatchScanResults(results: MutableList<ScanResult>) {
            val list = results.map { it.device }
            h.post { list.forEach { found(it) } }
        }

        override fun onScanFailed(errorCode: Int) {
            Log.w(TAG, "scan failed: $errorCode")
            h.post { scanning = false }
        }
    }

    private fun startScan() {
        val sc = adapter?.bluetoothLeScanner ?: return
        val filters = listOf(ScanFilter.Builder().setServiceUuid(ParcelUuid(SERVICE)).build())
        val settings = ScanSettings.Builder().setScanMode(ScanSettings.SCAN_MODE_LOW_LATENCY).build()
        try {
            sc.startScan(filters, settings, scanCallback)
            scanning = true
        } catch (e: Exception) {
            Log.w(TAG, "scan: $e")
        }
    }

    private fun stopScan() {
        if (!scanning) return
        scanning = false
        runCatching { adapter?.bluetoothLeScanner?.stopScan(scanCallback) }
    }

    /** A device offering our service was seen: read its info. */
    private fun found(device: BluetoothDevice) {
        if (!scanning || !ready) return
        // One exchange at a time: Android handles parallel connection
        // attempts poorly, and the device is seen again shortly.
        if (gatts.isNotEmpty()) return
        val key = device.address
        val now = SystemClock.elapsedRealtime()
        val last = lastTry[key]
        if (last != null && now - last < RETRY_MS) return
        if (lastTry.size > 64) lastTry.entries.removeAll { now - it.value > 60_000L }
        lastTry[key] = now
        val g: BluetoothGatt? = try {
            device.connectGatt(ctx, false, gattCallback, BluetoothDevice.TRANSPORT_LE)
        } catch (e: Exception) {
            Log.w(TAG, "connectGatt: $e")
            null
        }
        if (g == null) return
        gatts[key] = g
        h.postDelayed({ if (gatts[key] === g) finishGatt(g) }, GATT_TIMEOUT_MS)
    }

    private fun finishGatt(g: BluetoothGatt) {
        val key = g.device.address
        if (gatts[key] === g) gatts.remove(key)
        runCatching { g.disconnect() }
        runCatching { g.close() }
    }

    private val gattCallback = object : BluetoothGattCallback() {
        override fun onConnectionStateChange(gatt: BluetoothGatt, status: Int, newState: Int) {
            h.post {
                if (status == BluetoothGatt.GATT_SUCCESS && newState == BluetoothProfile.STATE_CONNECTED) {
                    if (!gatt.discoverServices()) finishGatt(gatt)
                } else {
                    finishGatt(gatt)
                }
            }
        }

        override fun onServicesDiscovered(gatt: BluetoothGatt, status: Int) {
            h.post {
                val ch = gatt.getService(SERVICE)?.getCharacteristic(INFO)
                if (status != BluetoothGatt.GATT_SUCCESS || ch == null || !gatt.readCharacteristic(ch)) finishGatt(gatt)
            }
        }

        // Android 13 and later.
        override fun onCharacteristicRead(
            gatt: BluetoothGatt,
            characteristic: BluetoothGattCharacteristic,
            value: ByteArray,
            status: Int,
        ) {
            val v = value.copyOf()
            h.post { gotInfo(gatt, v, status) }
        }

        // Before Android 13.
        @Deprecated("Deprecated in Java")
        override fun onCharacteristicRead(gatt: BluetoothGatt, characteristic: BluetoothGattCharacteristic, status: Int) {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) return
            @Suppress("DEPRECATION")
            val v = characteristic.value?.copyOf() ?: ByteArray(0)
            h.post { gotInfo(gatt, v, status) }
        }
    }

    private fun gotInfo(gatt: BluetoothGatt, value: ByteArray, status: Int) {
        val hst = host
        if (status != BluetoothGatt.GATT_SUCCESS || value.size < 3 || hst == null || !scanning) {
            finishGatt(gatt)
            return
        }
        val peerPsm = ((value[0].toInt() and 0xff) shl 8) or (value[1].toInt() and 0xff)
        val info = value.copyOfRange(2, value.size)
        val wanted = runCatching { hst.peer(info) }.getOrDefault(false)
        if (!wanted || peerPsm == 0) {
            finishGatt(gatt)
            return
        }
        val device = gatt.device
        Thread({
            var sock: BluetoothSocket? = null
            try {
                sock = device.createInsecureL2capChannel(peerPsm)
                sock.connect()
                bridge(sock, true, nameOf(device), hst)
            } catch (e: Exception) {
                Log.i(TAG, "l2cap connect: $e")
                runCatching { sock?.close() }
            }
            // The GATT link is not needed once the channel is open.
            h.post { finishGatt(gatt) }
        }, "fastshare-l2cap-connect").start()
    }

    // ---- L2CAP channels ----------------------------------------------------

    private fun acceptLoop(server: BluetoothServerSocket) {
        while (true) {
            val s = try {
                server.accept()
            } catch (e: IOException) {
                return // closed
            }
            bridge(s, false, nameOf(s.remoteDevice), host)
        }
    }

    private fun nameOf(d: BluetoothDevice?): String =
        runCatching { d?.name }.getOrNull()?.takeIf { it.isNotBlank() } ?: "Bluetooth"

    private fun bridge(sock: BluetoothSocket, initiator: Boolean, name: String, hst: BluetoothHost?) {
        if (hst == null) {
            runCatching { sock.close() }
            return
        }
        val pair = try {
            ParcelFileDescriptor.createSocketPair()
        } catch (e: IOException) {
            runCatching { sock.close() }
            return
        }
        val b = Bridge(sock, pair[0])
        synchronized(bridges) { bridges += b }
        b.start()
        try {
            hst.conn(pair[1].detachFd().toLong(), initiator, name)
        } catch (e: Exception) {
            b.close()
        }
    }

    /** Copies bytes between an L2CAP channel and the local end of a socket pair. */
    private inner class Bridge(private val sock: BluetoothSocket, private val local: ParcelFileDescriptor) {
        private var closed = false

        fun start() {
            val btIn = sock.inputStream
            val btOut = sock.outputStream
            val lIn = FileInputStream(local.fileDescriptor)
            val lOut = FileOutputStream(local.fileDescriptor)
            Thread({ pump(btIn, lOut) }, "fastshare-bt-rx").start()
            Thread({ pump(lIn, btOut) }, "fastshare-bt-tx").start()
        }

        private fun pump(src: InputStream, dst: OutputStream) {
            val buf = ByteArray(16 * 1024)
            try {
                while (true) {
                    val n = src.read(buf)
                    if (n < 0) break
                    if (n > 0) {
                        dst.write(buf, 0, n)
                        dst.flush()
                    }
                }
            } catch (ignored: IOException) {
            }
            close()
        }

        fun close() {
            synchronized(this) {
                if (closed) return
                closed = true
            }
            // shutdown wakes the thread blocked reading the local socket.
            runCatching { Os.shutdown(local.fileDescriptor, OsConstants.SHUT_RDWR) }
            runCatching { sock.close() }
            runCatching { local.close() }
            synchronized(bridges) { bridges -= this }
        }
    }
}

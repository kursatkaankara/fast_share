package com.kursatkaankara.fastshare

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.content.ContextCompat
import androidx.core.content.IntentCompat
import com.kursatkaankara.fastshare.ui.FastShareTheme
import com.kursatkaankara.fastshare.ui.MainScreen

class MainActivity : ComponentActivity() {
    companion object {
        @Volatile
        var visible = false
    }

    private val permissionRequest = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        Core.refreshBluetooth()
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        Core.init(this)
        askPermissions()
        if (savedInstanceState == null) handleIntent(intent)
        setContent {
            FastShareTheme {
                MainScreen()
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handleIntent(intent)
    }

    override fun onStart() {
        super.onStart()
        visible = true
    }

    override fun onResume() {
        super.onResume()
        // Permissions, Bluetooth or Location may have been changed in Settings.
        Core.refreshBluetooth()
    }

    override fun onStop() {
        visible = false
        super.onStop()
    }

    private fun askPermissions() {
        val wanted = mutableListOf<String>()
        when {
            Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU -> wanted += Manifest.permission.POST_NOTIFICATIONS
            Build.VERSION.SDK_INT < Build.VERSION_CODES.Q -> wanted += Manifest.permission.WRITE_EXTERNAL_STORAGE
        }
        // One request for everything: a second request at the same time
        // would be dropped.
        val st = Core.state.value
        if (st.bluetoothMode && st.btSupported) wanted += BtSupport.permissions()
        val missing = wanted.filter { ContextCompat.checkSelfPermission(this, it) != PackageManager.PERMISSION_GRANTED }
        if (missing.isNotEmpty()) permissionRequest.launch(missing.toTypedArray())
    }

    /** Files and text shared from other apps ("Paylaş" → FastShare). */
    private fun handleIntent(intent: Intent?) {
        intent ?: return
        when (intent.action) {
            Intent.ACTION_SEND -> {
                val uri = IntentCompat.getParcelableExtra(intent, Intent.EXTRA_STREAM, Uri::class.java)
                if (uri != null) {
                    Core.sendUris(listOf(uri))
                } else {
                    val text = intent.getStringExtra(Intent.EXTRA_TEXT) ?: intent.getCharSequenceExtra(Intent.EXTRA_TEXT)?.toString()
                    if (!text.isNullOrBlank()) {
                        if (Core.state.value.connected) {
                            Core.sendText(text) { Core.message("Metin gönderildi") }
                        } else {
                            Core.draft.value = text
                            Core.message("Metin hazır; bağlanınca Gönder'e dokunun")
                        }
                    }
                }
            }
            Intent.ACTION_SEND_MULTIPLE -> {
                val list = IntentCompat.getParcelableArrayListExtra(intent, Intent.EXTRA_STREAM, Uri::class.java)
                if (!list.isNullOrEmpty()) Core.sendUris(list)
            }
        }
        setIntent(Intent(this, MainActivity::class.java))
    }
}

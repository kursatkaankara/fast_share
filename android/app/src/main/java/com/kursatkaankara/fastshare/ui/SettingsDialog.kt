package com.kursatkaankara.fastshare.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.kursatkaankara.fastshare.BuildConfig
import com.kursatkaankara.fastshare.Core
import com.kursatkaankara.fastshare.UiState

@Composable
fun SettingsDialog(state: UiState, onDismiss: () -> Unit) {
    var name by remember { mutableStateOf(state.deviceName) }
    var internet by remember { mutableStateOf(state.internet) }
    var autoCopy by remember { mutableStateOf(Core.autoCopy) }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Ayarlar") },
        text = {
            Column {
                OutlinedTextField(
                    value = name,
                    onValueChange = { name = it.take(64) },
                    label = { Text("Cihaz adı") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                )
                Spacer(Modifier.height(14.dp))
                SwitchRow(
                    "İnternet üzerinden bağlantı",
                    "Farklı ağlardaki cihazlar BitTorrent DHT ağı ile birbirini bulur ve doğrudan bağlanır. Kapalıyken yalnızca yerel ağ kullanılır.",
                    internet,
                ) { internet = it }
                SwitchRow("Gelen metni panoya kopyala", "Gelen metinler otomatik olarak panoya alınır.", autoCopy) { autoCopy = it }
                Spacer(Modifier.height(8.dp))
                Text(
                    "Alınan dosyalar: İndirilenler/FastShare",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                Text(
                    "Sürüm ${BuildConfig.VERSION_NAME}",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        },
        confirmButton = {
            TextButton(onClick = {
                if (name.isNotBlank() && name != state.deviceName) Core.setDeviceName(name)
                if (internet != state.internet) Core.setInternet(internet)
                Core.autoCopy = autoCopy
                onDismiss()
            }) { Text("Kaydet") }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Vazgeç") } },
    )
}

@Composable
private fun SwitchRow(title: String, desc: String, checked: Boolean, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.bodyLarge)
            Text(desc, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Spacer(Modifier.width(12.dp))
        Switch(checked = checked, onCheckedChange = onChange)
    }
}

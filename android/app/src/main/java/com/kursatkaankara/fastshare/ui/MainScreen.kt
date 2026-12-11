package com.kursatkaankara.fastshare.ui

import android.content.ActivityNotFoundException
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.ExperimentalTextApi
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.OffsetMapping
import androidx.compose.ui.text.input.TransformedText
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.kursatkaankara.fastshare.Core
import com.kursatkaankara.fastshare.Item
import com.kursatkaankara.fastshare.Storage
import com.kursatkaankara.fastshare.TextItem
import com.kursatkaankara.fastshare.TransferItem
import com.kursatkaankara.fastshare.UiState
import com.kursatkaankara.fastshare.formatBytes
import com.kursatkaankara.fastshare.formatCode
import com.kursatkaankara.fastshare.formatEta
import com.kursatkaankara.fastshare.platformLabel
import kotlinx.coroutines.launch
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

private val timeFormat = SimpleDateFormat("HH:mm", Locale.forLanguageTag("tr"))

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun MainScreen() {
    val state by Core.state.collectAsStateWithLifecycle()
    val items by Core.items.collectAsStateWithLifecycle()
    val queue by Core.queue.collectAsStateWithLifecycle()
    val pending by Core.pendingShares.collectAsStateWithLifecycle()
    val snackbar = remember { SnackbarHostState() }
    var showSettings by remember { mutableStateOf(false) }

    LaunchedEffect(Unit) {
        Core.messages.collect { msg ->
            snackbar.currentSnackbarData?.dismiss()
            launch { snackbar.showSnackbar(msg) }
        }
    }

    val pickFiles = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        Core.sendUris(uris)
    }
    val pickMedia = rememberLauncherForActivityResult(ActivityResultContracts.PickMultipleVisualMedia()) { uris ->
        Core.sendUris(uris)
    }

    Scaffold(
        topBar = {
            TopAppBar(
                title = {
                    Column {
                        Text("FastShare", fontWeight = FontWeight.Bold)
                        Text(
                            state.deviceName,
                            style = MaterialTheme.typography.labelMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    }
                },
                actions = {
                    StatusChip(state)
                    IconButton(onClick = { showSettings = true }) {
                        Icon(Icons.Filled.Settings, contentDescription = "Ayarlar")
                    }
                },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
            )
        },
        snackbarHost = { SnackbarHost(snackbar) },
        containerColor = MaterialTheme.colorScheme.background,
    ) { pad ->
        LazyColumn(
            modifier = Modifier.imePadding(),
            contentPadding = PaddingValues(
                start = 16.dp, end = 16.dp,
                top = pad.calculateTopPadding() + 8.dp,
                bottom = pad.calculateBottomPadding() + 24.dp,
            ),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Core.initError?.let { err ->
                item { InfoCard("FastShare başlatılamadı: $err", error = true) }
            }
            item {
                when {
                    state.connected -> ConnectedCard(state)
                    state.searching -> SearchingCard(state)
                    else -> PairCard()
                }
            }
            if (pending.isNotEmpty() && !state.connected) {
                item {
                    InfoCard("${pending.size} paylaşılan dosya, bağlantı kurulunca gönderilecek.") {
                        TextButton(onClick = { Core.clearPending() }) { Text("Vazgeç") }
                    }
                }
            }
            item { TextCard(state.connected) }
            item {
                FilesCard(
                    connected = state.connected,
                    queue = queue,
                    onFiles = { pickFiles.launch(arrayOf("*/*")) },
                    onMedia = {
                        pickMedia.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageAndVideo))
                    },
                )
            }
            if (items.isNotEmpty()) {
                item {
                    Row(
                        Modifier.fillMaxWidth().padding(top = 8.dp, start = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text("Etkinlik", style = MaterialTheme.typography.titleMedium, modifier = Modifier.weight(1f))
                        TextButton(onClick = { Core.clearHistory() }) { Text("Temizle") }
                    }
                }
                items(items, key = { it.key }) { ItemRow(it) }
            }
        }
    }
    if (showSettings) SettingsDialog(state) { showSettings = false }
}

@Composable
private fun StatusChip(state: UiState) {
    val (label, color) = when {
        state.connected -> "Bağlı" to Ok
        state.reconnecting -> "Yeniden bağlanıyor" to Color(0xFFE39A12)
        state.searching -> "Aranıyor" to Color(0xFFE39A12)
        else -> "Bağlı değil" to MaterialTheme.colorScheme.outline
    }
    Row(
        Modifier
            .clip(RoundedCornerShape(50))
            .background(MaterialTheme.colorScheme.surfaceContainerHigh)
            .padding(horizontal = 10.dp, vertical = 5.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(Modifier.size(8.dp).clip(RoundedCornerShape(50)).background(color))
        Spacer(Modifier.width(6.dp))
        Text(label, style = MaterialTheme.typography.labelMedium)
    }
}

@Composable
private fun SectionCard(content: @Composable () -> Unit) {
    Card(
        shape = RoundedCornerShape(18.dp),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow),
        elevation = CardDefaults.cardElevation(defaultElevation = 1.dp),
        modifier = Modifier.fillMaxWidth(),
    ) {
        Column(Modifier.padding(18.dp)) { content() }
    }
}

@Composable
private fun InfoCard(text: String, error: Boolean = false, action: @Composable () -> Unit = {}) {
    Card(
        shape = RoundedCornerShape(14.dp),
        colors = CardDefaults.cardColors(
            containerColor = if (error) MaterialTheme.colorScheme.errorContainer else MaterialTheme.colorScheme.secondaryContainer,
        ),
        modifier = Modifier.fillMaxWidth(),
    ) {
        Row(Modifier.padding(start = 16.dp, end = 8.dp, top = 8.dp, bottom = 8.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(text, modifier = Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium)
            action()
        }
    }
}

/** Shows "123456" as "123 456" while editing. */
private object CodeTransformation : VisualTransformation {
    override fun filter(text: AnnotatedString): TransformedText {
        val raw = text.text
        val out = if (raw.length > 3) raw.substring(0, 3) + " " + raw.substring(3) else raw
        val mapping = object : OffsetMapping {
            override fun originalToTransformed(offset: Int) = if (offset > 3) offset + 1 else offset
            override fun transformedToOriginal(offset: Int) = (if (offset > 3) offset - 1 else offset).coerceAtMost(raw.length)
        }
        return TransformedText(AnnotatedString(out), mapping)
    }
}

private val codeStyle = TextStyle(
    fontFamily = FontFamily.Monospace,
    fontWeight = FontWeight.Bold,
    fontSize = 26.sp,
    letterSpacing = 4.sp,
    textAlign = TextAlign.Center,
)

@Composable
private fun PairCard() {
    var code by rememberSaveable { mutableStateOf("") }
    val join = {
        if (code.length == 6) {
            Core.join(code)
            code = ""
        }
    }
    SectionCard {
        Text("Eşleştir", style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold)
        Text(
            "Bir cihazda kod oluşturun, diğerinde bu kodu girin. Aynı Wi-Fi'daki cihazlar anında, farklı ağlardakiler internet üzerinden doğrudan bağlanır.",
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(16.dp))
        Button(onClick = { Core.generate() }, modifier = Modifier.fillMaxWidth().height(52.dp)) {
            Text("Kod oluştur", fontSize = 16.sp)
        }
        Row(Modifier.padding(vertical = 14.dp), verticalAlignment = Alignment.CenterVertically) {
            HorizontalDivider(Modifier.weight(1f))
            Text("  veya kod girin  ", color = MaterialTheme.colorScheme.onSurfaceVariant, style = MaterialTheme.typography.labelMedium)
            HorizontalDivider(Modifier.weight(1f))
        }
        OutlinedTextField(
            value = code,
            onValueChange = { v -> code = v.filter { it.isDigit() }.take(6) },
            modifier = Modifier.fillMaxWidth(),
            singleLine = true,
            textStyle = codeStyle,
            placeholder = { Text("000 000", style = codeStyle, modifier = Modifier.fillMaxWidth()) },
            visualTransformation = CodeTransformation,
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.NumberPassword, imeAction = ImeAction.Go),
            keyboardActions = KeyboardActions(onGo = { join() }),
            shape = RoundedCornerShape(14.dp),
        )
        Spacer(Modifier.height(10.dp))
        FilledTonalButton(onClick = join, enabled = code.length == 6, modifier = Modifier.fillMaxWidth().height(52.dp)) {
            Text("Bağlan", fontSize = 16.sp)
        }
    }
}

@OptIn(ExperimentalTextApi::class)
@Composable
private fun SearchingCard(state: UiState) {
    SectionCard {
        Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.CenterHorizontally) {
            Text(
                if (state.role == "host") "Bu kodu diğer cihaza girin" else "Aranan kod",
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            Text(
                formatCode(state.code),
                style = TextStyle(
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.Bold,
                    fontSize = 46.sp,
                    letterSpacing = 6.sp,
                    brush = Brush.linearGradient(listOf(Indigo, Cyan)),
                ),
                modifier = Modifier.padding(vertical = 6.dp),
            )
            if (state.role == "host") {
                TextButton(onClick = {
                    Core.copyToClipboard(state.code)
                    Core.message("Kod kopyalandı")
                }) { Text("Kodu kopyala") }
            }
            Row(Modifier.padding(vertical = 10.dp), verticalAlignment = Alignment.CenterVertically) {
                CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
                Spacer(Modifier.width(10.dp))
                Text(
                    state.detail.ifBlank { "Aranıyor…" },
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    textAlign = TextAlign.Center,
                )
            }
            OutlinedButton(onClick = { Core.stop() }) { Text("İptal") }
        }
    }
}

@Composable
private fun ConnectedCard(state: UiState) {
    val peer = state.peer
    SectionCard {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Box(
                Modifier
                    .size(48.dp)
                    .clip(RoundedCornerShape(14.dp))
                    .background(MaterialTheme.colorScheme.primaryContainer),
                contentAlignment = Alignment.Center,
            ) {
                Text(if (peer?.platform == "android") "📱" else "💻", fontSize = 24.sp)
            }
            Spacer(Modifier.width(14.dp))
            Column(Modifier.weight(1f)) {
                Text(
                    peer?.name ?: "",
                    style = MaterialTheme.typography.titleMedium,
                    fontWeight = FontWeight.Bold,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                val via = if (state.via == "lan") "Yerel ağ" else "İnternet · doğrudan"
                Text(
                    "$via · ${platformLabel(peer?.platform ?: "")}",
                    style = MaterialTheme.typography.bodySmall,
                    color = if (state.via == "lan") Ok else Cyan,
                )
            }
            TextButton(onClick = { Core.stop() }) { Text("Bağlantıyı kes") }
        }
    }
}

@Composable
private fun TextCard(connected: Boolean) {
    val draft by Core.draft.collectAsStateWithLifecycle()
    val clipboard = LocalClipboardManager.current
    SectionCard {
        Text("Metin gönder", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
        Spacer(Modifier.height(8.dp))
        OutlinedTextField(
            value = draft,
            onValueChange = { Core.draft.value = it },
            modifier = Modifier.fillMaxWidth(),
            minLines = 3,
            maxLines = 8,
            placeholder = { Text("Metni yazın veya yapıştırın…") },
            shape = RoundedCornerShape(14.dp),
        )
        Spacer(Modifier.height(10.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            OutlinedButton(
                onClick = {
                    val t = clipboard.getText()?.text
                    if (t.isNullOrEmpty()) Core.message("Pano boş") else Core.draft.value = t
                },
                modifier = Modifier.weight(1f),
            ) { Text("Panodan yapıştır") }
            Button(
                onClick = { Core.sendText(draft) { Core.draft.value = "" } },
                enabled = connected && draft.isNotBlank(),
                modifier = Modifier.weight(1f),
            ) { Text("Gönder") }
        }
    }
}

@Composable
private fun FilesCard(connected: Boolean, queue: Int, onFiles: () -> Unit, onMedia: () -> Unit) {
    SectionCard {
        Text("Dosya gönder", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
        Spacer(Modifier.height(10.dp))
        Button(onClick = onFiles, modifier = Modifier.fillMaxWidth().height(54.dp)) {
            Text("Dosya seç ve gönder", fontSize = 16.sp)
        }
        Spacer(Modifier.height(8.dp))
        OutlinedButton(onClick = onMedia, modifier = Modifier.fillMaxWidth()) {
            Text("Fotoğraf / video seç")
        }
        val hint = when {
            queue > 1 -> "$queue dosya sırada"
            !connected -> "Seçtiğiniz dosyalar bağlantı kurulunca gönderilir."
            else -> ""
        }
        if (hint.isNotEmpty()) {
            Text(
                hint,
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(top = 8.dp),
            )
        }
    }
}

@Composable
private fun ItemRow(item: Item) {
    Card(
        shape = RoundedCornerShape(14.dp),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerLow),
        modifier = Modifier.fillMaxWidth(),
    ) {
        item.text?.let { TextRow(it) }
        item.transfer?.let { TransferRow(it) }
    }
}

@Composable
private fun RowIcon(emoji: String, incoming: Boolean) {
    Box(
        Modifier
            .size(38.dp)
            .clip(RoundedCornerShape(11.dp))
            .background(if (incoming) Ok.copy(alpha = 0.15f) else Indigo.copy(alpha = 0.13f)),
        contentAlignment = Alignment.Center,
    ) { Text(emoji, fontSize = 18.sp) }
}

@Composable
private fun TextRow(t: TextItem) {
    Row(Modifier.padding(12.dp), verticalAlignment = Alignment.Top) {
        RowIcon(if (t.dir == "in") "💬" else "✉️", t.dir == "in")
        Spacer(Modifier.width(12.dp))
        Column(Modifier.weight(1f)) {
            Text(
                (if (t.dir == "in") "Gelen metin" else "Gönderilen metin") + " · " + timeFormat.format(Date(t.time)),
                style = MaterialTheme.typography.labelSmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            SelectionContainer { Text(t.text, style = MaterialTheme.typography.bodyMedium) }
        }
        TextButton(onClick = {
            Core.copyToClipboard(t.text)
            Core.message("Panoya kopyalandı")
        }) { Text("Kopyala") }
    }
}

@Composable
private fun TransferRow(t: TransferItem) {
    val ctx = LocalContext.current
    Row(Modifier.padding(12.dp), verticalAlignment = Alignment.CenterVertically) {
        RowIcon(if (t.dir == "in") "⬇️" else "⬆️", t.dir == "in")
        Spacer(Modifier.width(12.dp))
        Column(Modifier.weight(1f)) {
            Text(
                (if (t.rel.isNotEmpty()) t.rel + "/" else "") + t.name,
                style = MaterialTheme.typography.bodyMedium,
                fontWeight = FontWeight.SemiBold,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (t.active) {
                Spacer(Modifier.height(6.dp))
                if (t.size > 0) {
                    LinearProgressIndicator(
                        progress = { (t.done.toFloat() / t.size.toFloat()).coerceIn(0f, 1f) },
                        modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(4.dp)),
                    )
                } else {
                    LinearProgressIndicator(Modifier.fillMaxWidth().clip(RoundedCornerShape(4.dp)))
                }
                var sub = formatBytes(t.done) + " / " + formatBytes(t.size)
                if (t.speed > 0) {
                    sub += " · " + formatBytes(t.speed.toLong()) + "/s"
                    if (t.size > 0) sub += " · " + formatEta((t.size - t.done) / t.speed) + " kaldı"
                }
                Text(sub, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            } else {
                val label = when (t.status) {
                    "done" -> if (t.dir == "in") "Alındı" else "Gönderildi"
                    "failed" -> "Başarısız"
                    "canceled" -> "İptal edildi"
                    else -> t.status
                }
                val err = if (t.error.isNotEmpty()) " · " + t.error else ""
                Text(
                    formatBytes(if (t.size >= 0) t.size else t.done) + " · " + label + err + " · " + timeFormat.format(Date(t.time)),
                    style = MaterialTheme.typography.labelSmall,
                    color = if (t.status == "done") MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.error,
                )
            }
        }
        if (t.active) {
            TextButton(onClick = { Core.cancel(t.id) }) { Text("İptal") }
        } else if (t.status == "done" && t.dir == "in" && t.path.isNotEmpty()) {
            TextButton(onClick = {
                val intent = Storage.viewIntent(ctx, t.path, t.name)
                try {
                    if (intent != null) ctx.startActivity(intent) else Core.message("Dosya açılamadı")
                } catch (ignored: ActivityNotFoundException) {
                    Core.message("Bu dosyayı açabilecek bir uygulama yok")
                } catch (ignored: SecurityException) {
                    Core.message("Dosya açılamadı")
                }
            }) { Text("Aç") }
        }
    }
}

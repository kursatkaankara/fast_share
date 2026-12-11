package com.kursatkaankara.fastshare

import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.media.MediaScannerConnection
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.os.ParcelFileDescriptor
import android.provider.MediaStore
import android.provider.OpenableColumns
import android.webkit.MimeTypeMap
import androidx.core.content.FileProvider
import java.io.File
import java.io.IOException
import java.util.concurrent.ConcurrentHashMap

/**
 * Stores incoming files in the public Downloads/FastShare folder and opens
 * outgoing files. File descriptors are handed to the Go engine which reads
 * and writes them directly, so no data is copied twice.
 */
object Storage {
    private class Output(val uri: Uri?, val file: File?)

    private val outputs = ConcurrentHashMap<String, Output>()

    fun mimeOf(name: String): String {
        val ext = name.substringAfterLast('.', "").lowercase()
        return MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext) ?: "application/octet-stream"
    }

    fun openOutput(ctx: Context, handle: String, name: String, rel: String): Long {
        val sub = if (rel.isEmpty()) "FastShare" else "FastShare/$rel"
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            val resolver = ctx.contentResolver
            val values = ContentValues().apply {
                put(MediaStore.MediaColumns.DISPLAY_NAME, name)
                put(MediaStore.MediaColumns.MIME_TYPE, mimeOf(name))
                put(MediaStore.MediaColumns.RELATIVE_PATH, Environment.DIRECTORY_DOWNLOADS + "/" + sub)
                put(MediaStore.MediaColumns.IS_PENDING, 1)
            }
            val uri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
                ?: throw IOException("Dosya oluşturulamadı")
            val pfd: ParcelFileDescriptor? = try {
                resolver.openFileDescriptor(uri, "w")
            } catch (e: Exception) {
                null
            }
            if (pfd == null) {
                runCatching { resolver.delete(uri, null, null) }
                throw IOException("Dosya açılamadı")
            }
            outputs[handle] = Output(uri, null)
            return pfd.detachFd().toLong()
        }
        var dir = File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), sub)
        if (!dir.isDirectory && !dir.mkdirs()) {
            // No storage permission: fall back to the app's own folder.
            dir = File(ctx.getExternalFilesDir(Environment.DIRECTORY_DOWNLOADS), sub)
            dir.mkdirs()
        }
        val file = uniqueFile(dir, name)
        val pfd = ParcelFileDescriptor.open(
            file,
            ParcelFileDescriptor.MODE_CREATE or ParcelFileDescriptor.MODE_WRITE_ONLY or ParcelFileDescriptor.MODE_TRUNCATE,
        )
        outputs[handle] = Output(null, file)
        return pfd.detachFd().toLong()
    }

    fun finishOutput(ctx: Context, handle: String, ok: Boolean): String {
        val o = outputs.remove(handle) ?: return ""
        if (o.uri != null) {
            val resolver = ctx.contentResolver
            return if (ok) {
                val v = ContentValues().apply { put(MediaStore.MediaColumns.IS_PENDING, 0) }
                resolver.update(o.uri, v, null, null)
                o.uri.toString()
            } else {
                runCatching { resolver.delete(o.uri, null, null) }
                ""
            }
        }
        val f = o.file ?: return ""
        return if (ok) {
            MediaScannerConnection.scanFile(ctx, arrayOf(f.absolutePath), null, null)
            f.absolutePath
        } else {
            f.delete()
            ""
        }
    }

    private fun uniqueFile(dir: File, name: String): File {
        var f = File(dir, name)
        if (!f.exists()) return f
        val dot = name.lastIndexOf('.')
        val stem = if (dot > 0) name.substring(0, dot) else name
        val ext = if (dot > 0) name.substring(dot) else ""
        var i = 2
        while (f.exists()) {
            f = File(dir, "$stem ($i)$ext")
            i++
        }
        return f
    }

    /** Name and size of a document picked or shared by another app. */
    fun describe(ctx: Context, uri: Uri): Pair<String, Long> {
        var name: String? = null
        var size = -1L
        runCatching {
            ctx.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)?.use { c ->
                if (c.moveToFirst()) {
                    val ni = c.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                    val si = c.getColumnIndex(OpenableColumns.SIZE)
                    if (ni >= 0 && !c.isNull(ni)) name = c.getString(ni)
                    if (si >= 0 && !c.isNull(si)) size = c.getLong(si)
                }
            }
        }
        if (name.isNullOrBlank()) name = uri.lastPathSegment?.substringAfterLast('/') ?: "dosya"
        if (size < 0 && uri.scheme == "file") size = File(uri.path ?: "").length()
        return Pair(name!!, size)
    }

    /** Intent that opens a received file with a suitable app. */
    fun viewIntent(ctx: Context, path: String, name: String): Intent? {
        val uri = when {
            path.startsWith("content://") -> Uri.parse(path)
            path.isNotEmpty() -> runCatching {
                FileProvider.getUriForFile(ctx, ctx.packageName + ".files", File(path))
            }.getOrNull()
            else -> null
        } ?: return null
        return Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, mimeOf(name))
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
        }
    }
}

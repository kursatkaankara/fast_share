package com.kursatkaankara.fastshare.ui

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color

val Indigo = Color(0xFF5B5BF0)
val Cyan = Color(0xFF0AB3D0)
val Ok = Color(0xFF1FA971)

private val Light = lightColorScheme(
    primary = Indigo,
    onPrimary = Color.White,
    primaryContainer = Color(0xFFE3E3FF),
    onPrimaryContainer = Color(0xFF14146B),
    secondary = Cyan,
    onSecondary = Color.White,
    secondaryContainer = Color(0xFFD3F4FA),
    onSecondaryContainer = Color(0xFF003640),
    background = Color(0xFFF4F6FB),
    surface = Color(0xFFF4F6FB),
    surfaceContainerLow = Color.White,
    surfaceContainer = Color.White,
    surfaceContainerHigh = Color(0xFFF0F2F8),
)

private val Dark = darkColorScheme(
    primary = Color(0xFF9D9DFF),
    onPrimary = Color(0xFF16166B),
    primaryContainer = Color(0xFF2E2E8F),
    onPrimaryContainer = Color(0xFFE3E3FF),
    secondary = Color(0xFF55D8EE),
    onSecondary = Color(0xFF003640),
    background = Color(0xFF0E111A),
    surface = Color(0xFF0E111A),
    surfaceContainerLow = Color(0xFF171B27),
    surfaceContainer = Color(0xFF171B27),
    surfaceContainerHigh = Color(0xFF1E2331),
)

@Composable
fun FastShareTheme(content: @Composable () -> Unit) {
    MaterialTheme(colorScheme = if (isSystemInDarkTheme()) Dark else Light, content = content)
}

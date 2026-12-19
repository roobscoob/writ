package ly.hall.writ.ui

import androidx.compose.foundation.isSystemInDarkTheme
import android.os.Build
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.dynamicDarkColorScheme
import androidx.compose.material3.dynamicLightColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext

@Composable
fun WritTheme(content: @Composable () -> Unit) {
    val context = LocalContext.current
    val dark = isSystemInDarkTheme()
    // Material You where the system has it; writ's own blue-grey otherwise.
    val scheme = when {
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.S -> if (dark) dynamicDarkColorScheme(context) else dynamicLightColorScheme(context)
        dark -> darkColorScheme(primary = Color(0xFF9CCAFF), secondary = Color(0xFFBBC7DB), tertiary = Color(0xFFD7BEE4))
        else -> lightColorScheme(primary = Color(0xFF2F6197), secondary = Color(0xFF535F70), tertiary = Color(0xFF6B5778))
    }
    MaterialTheme(colorScheme = scheme, content = content)
}

/** Colours for grant states, readable on either scheme. */
@Composable
fun stateColor(state: String): Pair<Color, Color> {
    val c = MaterialTheme.colorScheme
    return when (state) {
        "pending" -> c.tertiaryContainer to c.onTertiaryContainer
        "active" -> c.primaryContainer to c.onPrimaryContainer
        "denied", "revoked" -> c.errorContainer to c.onErrorContainer
        else -> c.surfaceVariant to c.onSurfaceVariant
    }
}

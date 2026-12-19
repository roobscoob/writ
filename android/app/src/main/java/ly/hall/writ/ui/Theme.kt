package ly.hall.writ.ui

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.dynamicDarkColorScheme
import androidx.compose.material3.dynamicLightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext

@Composable
fun WritTheme(content: @Composable () -> Unit) {
    val context = LocalContext.current
    val scheme = if (isSystemInDarkTheme()) dynamicDarkColorScheme(context) else dynamicLightColorScheme(context)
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

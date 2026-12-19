package ly.hall.writ.ui

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/** A circle with the agent's initial, coloured by its name so each agent is recognisable. */
@Composable
fun AgentAvatar(agent: String, size: Dp = 40.dp) {
    val palette = listOf(
        MaterialTheme.colorScheme.primaryContainer to MaterialTheme.colorScheme.onPrimaryContainer,
        MaterialTheme.colorScheme.secondaryContainer to MaterialTheme.colorScheme.onSecondaryContainer,
        MaterialTheme.colorScheme.tertiaryContainer to MaterialTheme.colorScheme.onTertiaryContainer,
    )
    val (bg, fg) = palette[Math.floorMod(agent.hashCode(), palette.size)]
    Box(
        Modifier.size(size).clip(CircleShape).background(bg),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            agent.firstOrNull()?.uppercase() ?: "?",
            color = fg,
            fontWeight = FontWeight.SemiBold,
            fontSize = (size.value * 0.42f).sp,
        )
    }
}

/** The machines as small chips; "*" is "All machines". */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun MachineChips(machines: List<String>, modifier: Modifier = Modifier) {
    FlowRow(modifier, horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        machines.forEach { m ->
            Surface(
                color = MaterialTheme.colorScheme.surfaceContainerHighest,
                contentColor = MaterialTheme.colorScheme.onSurface,
                shape = RoundedCornerShape(8.dp),
            ) {
                Text(
                    if (m == "*") "All machines" else m,
                    style = MaterialTheme.typography.labelMedium,
                    modifier = Modifier.padding(horizontal = 8.dp, vertical = 4.dp),
                )
            }
        }
    }
}

@Composable
fun StateBadge(state: String) {
    val (bg, fg) = stateColor(state)
    Surface(color = bg, contentColor = fg, shape = RoundedCornerShape(50)) {
        Text(
            state,
            style = MaterialTheme.typography.labelMedium,
            modifier = Modifier.padding(horizontal = 10.dp, vertical = 3.dp),
        )
    }
}

/** A quoted block: what the agent said, set apart from writ's own text. */
@Composable
fun QuoteBlock(text: String, modifier: Modifier = Modifier, maxLines: Int = Int.MAX_VALUE) {
    Row(modifier.height(IntrinsicSize.Min)) {
        Box(
            Modifier.width(3.dp).fillMaxHeight().clip(RoundedCornerShape(2.dp))
                .background(MaterialTheme.colorScheme.outlineVariant),
        )
        Text(
            text,
            style = MaterialTheme.typography.bodyMedium,
            fontStyle = FontStyle.Normal,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            maxLines = maxLines,
            overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
            modifier = Modifier.padding(start = 12.dp),
        )
    }
}

val Success = Color(0xFF2E9E5B)
val Failure = Color(0xFFE5484D)

/** A session's outcome: running (pulsing), its exit status, or why it ended. */
@Composable
fun ExitBadge(running: Boolean, exitStatus: Int?, endReason: String?) {
    when {
        running -> {
            val pulse by rememberInfiniteTransition(label = "running").animateFloat(
                initialValue = 1f, targetValue = 0.25f,
                animationSpec = infiniteRepeatable(tween(700), RepeatMode.Reverse),
                label = "pulse",
            )
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Box(Modifier.size(8.dp).alpha(pulse).clip(CircleShape).background(Success))
                Text("running", style = MaterialTheme.typography.labelMedium, color = Success)
            }
        }
        exitStatus != null -> {
            val ok = exitStatus == 0
            Surface(
                color = (if (ok) Success else Failure).copy(alpha = 0.15f),
                contentColor = if (ok) Success else Failure,
                shape = RoundedCornerShape(50),
            ) {
                Text(
                    "exit $exitStatus",
                    style = MaterialTheme.typography.labelMedium,
                    modifier = Modifier.padding(horizontal = 8.dp, vertical = 2.dp),
                )
            }
        }
        else -> Text(
            endReason?.takeIf { it.isNotEmpty() } ?: "ended",
            style = MaterialTheme.typography.labelMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

/** "30 min", "2 h", "1 h 15 min", "3 days": for how long access would last. */
fun humanSpan(d: java.time.Duration): String {
    val m = d.toMinutes().coerceAtLeast(1)
    return when {
        m < 60 -> "$m min"
        m < 60 * 24 -> if (m % 60 == 0L) "${m / 60} h" else "${m / 60} h ${m % 60} min"
        else -> {
            val days = m / (60 * 24)
            if (days == 1L) "1 day" else "$days days"
        }
    }
}

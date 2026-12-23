package ly.hall.writ.ui

import android.content.Intent
import android.view.HapticFeedbackConstants
import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Block
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.Info
import androidx.compose.material.icons.filled.ChevronRight
import androidx.compose.material.icons.filled.Tune
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.IconButton
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.scale
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.fragment.app.FragmentActivity
import java.time.Duration
import java.time.Instant
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import ly.hall.writ.ApproveActivity
import ly.hall.writ.MainActivity
import ly.hall.writ.data.Grant
import ly.hall.writ.data.Prefs
import ly.hall.writ.data.parseTime
import ly.hall.writ.notify.Notify
import ly.hall.writ.ssh.SigningCancelled

private sealed interface SheetState {
    data object Loading : SheetState
    data class Failed(val message: String) : SheetState
    data class Gone(val message: String) : SheetState
    data class Review(val grant: Grant, val error: String? = null, val busy: Boolean = false) : SheetState
    data class Denying(val grant: Grant, val error: String? = null, val busy: Boolean = false) : SheetState
    data class Done(val approved: Boolean, val message: String) : SheetState
}

/** One request, as a sheet over whatever is on screen, with Approve and Deny. */
@Composable
fun ApproveSheet(grantId: String, mode: String, onClose: () -> Unit) {
    val context = LocalContext.current
    val activity = context as FragmentActivity
    val view = LocalView.current
    val prefs = remember { Prefs(context) }
    val scope = rememberCoroutineScope()
    var state by remember(grantId) { mutableStateOf<SheetState>(SheetState.Loading) }
    var shown by remember { mutableStateOf(false) }

    fun approve(g: Grant, reviewedFallback: Boolean = false) {
        state = SheetState.Review(g, busy = true)
        scope.launch {
            try {
                dismissKeyguard(activity)
                val (lease, fallback) = requestedLease(g)
                if (fallback && !reviewedFallback) {
                    state = SheetState.Review(g)
                    return@launch
                }
                val approved = approveGrant(prefs, activity, g, g.requestedMachines, lease)
                Notify.cancel(context, g.id)
                view.performHapticFeedback(HapticFeedbackConstants.CONFIRM)
                val until = parseTime(approved.expiresAt)?.clock() ?: lease.clock()
                state = SheetState.Done(true, "Approved until $until")
            } catch (e: SigningCancelled) {
                state = SheetState.Review(g, error = "Not approved: ${e.message}")
            } catch (e: Exception) {
                state = SheetState.Review(g, error = e.message ?: e.toString())
            }
        }
    }

    fun deny(g: Grant, reason: String) {
        state = SheetState.Denying(g, busy = true)
        scope.launch {
            try {
                prefs.api().deny(g.id, reason)
                Notify.cancel(context, g.id)
                view.performHapticFeedback(HapticFeedbackConstants.REJECT)
                state = SheetState.Done(false, "Denied")
            } catch (e: Exception) {
                state = SheetState.Denying(g, error = e.message ?: e.toString())
            }
        }
    }

    var retry by remember(grantId) { mutableIntStateOf(0) }
    LaunchedEffect(grantId, mode, retry) {
        shown = true
        state = SheetState.Loading
        val g = try {
            prefs.api().grant(grantId)
        } catch (e: Exception) {
            state = SheetState.Failed(e.message ?: e.toString())
            return@LaunchedEffect
        }
        if (g.state != "pending") {
            Notify.cancel(context, g.id)
            state = SheetState.Gone(
                when (g.state) {
                    "active" -> "Already approved${g.approver?.let { " by $it" } ?: ""}."
                    "denied" -> "Already denied."
                    "lapsed" -> "This request lapsed before anyone answered it."
                    "revoked" -> "That access was approved and has since been revoked."
                    "expired" -> "That access was approved and has since expired."
                    else -> "This request is ${g.state}."
                },
            )
            return@LaunchedEffect
        }
        state = SheetState.Review(g)
        when (mode) {
            ApproveActivity.MODE_APPROVE -> approve(g)
            ApproveActivity.MODE_DENY -> state = SheetState.Denying(g)
        }
    }

    // Decided on another device while this is open: nothing left to ask, so
    // go. Not while something is being sent or signed here; that finds out by
    // itself.
    val waiting = when (val s = state) {
        is SheetState.Review -> !s.busy
        is SheetState.Denying -> !s.busy
        else -> false
    }
    LaunchedEffect(grantId, waiting) {
        while (waiting) {
            delay(2000)
            val now = runCatching { prefs.api().grant(grantId) }.getOrNull() ?: continue
            if (now.state != "pending") {
                Notify.cancel(context, grantId)
                onClose()
                break
            }
        }
    }

    // Finished one way or another: close by itself.
    LaunchedEffect(state) {
        when (state) {
            is SheetState.Done -> { delay(1500); onClose() }
            is SheetState.Gone -> { delay(2500); onClose() }
            else -> {}
        }
    }

    val busy = (state as? SheetState.Review)?.busy == true || (state as? SheetState.Denying)?.busy == true
    // Back while the fingerprint prompt is up cancels the prompt; it mustn't
    // also close the sheet, or a cancelled fingerprint loses the request.
    BackHandler(enabled = busy) {}

    Box(Modifier.fillMaxSize()) {
        // The scrim: tapping outside closes, as a sheet should.
        Box(
            Modifier.fillMaxSize().background(Color.Black.copy(alpha = 0.45f))
                .clickable(remember { MutableInteractionSource() }, indication = null) {
                    if (!busy) onClose()
                },
        )
        AnimatedVisibility(
            visible = shown,
            enter = slideInVertically(tween(250)) { it } + fadeIn(tween(150)),
            modifier = Modifier.align(Alignment.BottomCenter).statusBarsPadding(),
        ) {
            Surface(
                shape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp),
                color = MaterialTheme.colorScheme.surfaceContainerLow,
                tonalElevation = 3.dp,
                modifier = Modifier.widthIn(max = 520.dp).fillMaxWidth(),
            ) {
                val sheetScroll = key(state::class) { rememberScrollState() }
                Column(
                    Modifier.safeDrawingPadding().verticalScroll(sheetScroll)
                        .padding(horizontal = 24.dp, vertical = 24.dp),
                ) {
                    AnimatedContent(
                        targetState = state,
                        contentKey = { it::class },
                        transitionSpec = { fadeIn(tween(180)) togetherWith fadeOut(tween(120)) },
                        label = "sheet",
                    ) { s ->
                        when (s) {
                            SheetState.Loading -> Box(Modifier.fillMaxWidth().height(160.dp), contentAlignment = Alignment.Center) {
                                CircularProgressIndicator()
                            }
                            is SheetState.Failed -> Message(Icons.Filled.Info, "Couldn't load the request", s.message) {
                                Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                                    TextButton(onClick = onClose) { Text("Close") }
                                    Button(onClick = { retry++ }) { Text("Try again") }
                                }
                            }
                            is SheetState.Gone -> Message(Icons.Filled.Info, "Nothing to decide", s.message) {
                                TextButton(onClick = onClose) { Text("Close") }
                            }
                            is SheetState.Review -> ReviewContent(
                                s,
                                onApprove = { fallback -> approve(s.grant, fallback) },
                                onDeny = { state = SheetState.Denying(s.grant) },
                                onAdjust = {
                                    context.startActivity(
                                        Intent(context, MainActivity::class.java)
                                            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
                                            .putExtra(Notify.EXTRA_GRANT, s.grant.id),
                                    )
                                    onClose()
                                },
                            )
                            is SheetState.Denying -> DenyContent(
                                s,
                                onDeny = { reason -> deny(s.grant, reason) },
                                onBack = { state = SheetState.Review(s.grant) },
                            )
                            is SheetState.Done -> DoneContent(s)
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun ReviewContent(s: SheetState.Review, onApprove: (Boolean) -> Unit, onDeny: () -> Unit, onAdjust: () -> Unit) {
    val g = s.grant
    var details by remember(g.id) { mutableStateOf(false) }
    var reviewing by remember(g.id) { mutableStateOf(false) }
    var now by remember(g.id) { mutableStateOf(Instant.now()) }
    LaunchedEffect(g.id, s.busy) {
        while (!s.busy) {
            now = Instant.now()
            delay(15_000)
        }
    }
    val (lease, fellBack) = requestedLease(g, now)
    val colors = MaterialTheme.colorScheme
    val machines = g.requestedMachines
    val broad = "*" in machines
    var clipped by remember(g.id) { mutableStateOf(false) }
    var targetClipped by remember(g.id) { mutableStateOf(false) }
    val reviewScope = clipped || targetClipped || machines.size > 1
    val duration = humanSpan(if (fellBack) FALLBACK_LEASE else Duration.between(now, lease))
    val target = when {
        broad -> "All machines"
        machines.size > 1 -> "${machines.size} machines"
        else -> machinesLabel(machines)
    }
    if (details) {
        AlertDialog(
            onDismissRequest = { details = false },
            title = { Text("Request details") },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    Text(g.agent, style = MaterialTheme.typography.titleMedium)
                    MachineChips(machines)
                    Text(if (fellBack) "New duration: $duration" else "Until ${lease.clock()} · $duration")
                    Text("The agent can extend access up to 7 days without asking again. You’ll be notified.")
                    Text("SSH fingerprint: ${g.publicKeyFingerprint}", fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall)
                    Text(g.name, style = MaterialTheme.typography.titleMedium)
                    Text(g.reason)
                }
            },
            dismissButton = { TextButton(onClick = onAdjust, enabled = !s.busy) { Text("Adjust access") } },
            confirmButton = {
                if (reviewing) {
                    Button(onClick = { details = false; onApprove(fellBack) }, enabled = !s.busy) {
                        Text(if (fellBack) "Approve for $duration" else "Approve")
                    }
                } else {
                    TextButton(onClick = { details = false }) { Text("Back") }
                }
            },
        )
    }
    Column(verticalArrangement = Arrangement.spacedBy(20.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            AgentAvatar(g.agent, 44.dp)
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text(
                    g.agent,
                    style = MaterialTheme.typography.titleLarge,
                    maxLines = 2, overflow = TextOverflow.Ellipsis,
                    onTextLayout = { clipped = it.hasVisualOverflow },
                )
                Text(
                    "SSH to $target",
                    style = MaterialTheme.typography.bodyLarge,
                    color = if (broad) colors.error else colors.onSurfaceVariant,
                    maxLines = 2, overflow = TextOverflow.Ellipsis,
                    onTextLayout = { targetClipped = it.hasVisualOverflow },
                )
            }
            IconButton(onClick = onAdjust, enabled = !s.busy) {
                Icon(Icons.Filled.Tune, "Adjust access", tint = colors.onSurfaceVariant)
            }
        }
        Surface(
            onClick = { reviewing = false; details = true }, enabled = !s.busy,
            shape = MaterialTheme.shapes.large, color = colors.surfaceContainerHigh,
        ) {
            Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(g.name, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium,
                        maxLines = 2, overflow = TextOverflow.Ellipsis)
                    Icon(Icons.Filled.ChevronRight, "Read full request", tint = colors.onSurfaceVariant)
                }
                Text(g.reason, style = MaterialTheme.typography.bodyLarge, color = colors.onSurfaceVariant,
                    maxLines = 3, overflow = TextOverflow.Ellipsis)
            }
        }
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(
                if (fellBack) "New duration: $duration" else "$duration · Until ${lease.clock()}",
                style = MaterialTheme.typography.titleMedium,
            )
            if (fellBack) {
                Text("The requested time is up or nearly over.", style = MaterialTheme.typography.bodyMedium, color = colors.error)
            }
            Text("The agent can extend access up to 7 days.", style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
        }
        s.error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium) }
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            OutlinedButton(
                onClick = onDeny,
                enabled = !s.busy,
                modifier = Modifier.weight(1f).heightIn(min = 56.dp),
                colors = ButtonDefaults.outlinedButtonColors(contentColor = MaterialTheme.colorScheme.error),
            ) { Text("Deny", style = MaterialTheme.typography.titleMedium) }
            Button(
                onClick = {
                    if (reviewScope) {
                        reviewing = true
                        details = true
                    } else onApprove(fellBack)
                },
                enabled = !s.busy,
                modifier = Modifier.weight(1.4f).heightIn(min = 56.dp),
            ) {
                if (s.busy) CircularProgressIndicator(Modifier.size(22.dp), strokeWidth = 2.dp, color = MaterialTheme.colorScheme.onPrimary)
                else Text(
                    when {
                        reviewScope -> "Review"
                        fellBack -> "Approve for $duration"
                        else -> "Approve"
                    },
                    style = MaterialTheme.typography.titleMedium,
                    textAlign = TextAlign.Center,
                )
            }
        }
    }
}

private val denyChips = listOf("Not now", "Too broad", "Ask me first")

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun DenyContent(s: SheetState.Denying, onDeny: (String) -> Unit, onBack: () -> Unit) {
    val g = s.grant
    var reason by remember(g.id) { mutableStateOf("") }
    Column(verticalArrangement = Arrangement.spacedBy(14.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            AgentAvatar(g.agent, 44.dp)
            Column(Modifier.weight(1f)) {
                Text("Deny ${g.agent}'s request", style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.onSurfaceVariant)
                Text(g.name, style = MaterialTheme.typography.titleLarge, maxLines = 2)
            }
        }
        Text("Tell the agent why (optional):", style = MaterialTheme.typography.bodyMedium)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            denyChips.forEach { c ->
                FilterChip(enabled = !s.busy, selected = reason == c, onClick = { reason = if (reason == c) "" else c }, label = { Text(c) })
            }
        }
        OutlinedTextField(
            reason, { reason = it },
            enabled = !s.busy,
            placeholder = { Text("Or type a reason") },
            modifier = Modifier.fillMaxWidth(),
            maxLines = 3,
        )
        s.error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium) }
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            OutlinedButton(onClick = onBack, enabled = !s.busy, modifier = Modifier.weight(1f).heightIn(min = 56.dp)) { Text("Back") }
            Button(
                onClick = { onDeny(reason.trim()) },
                enabled = !s.busy,
                modifier = Modifier.weight(1.4f).heightIn(min = 56.dp),
                colors = ButtonDefaults.buttonColors(
                    containerColor = MaterialTheme.colorScheme.error,
                    contentColor = MaterialTheme.colorScheme.onError,
                ),
            ) {
                if (s.busy) CircularProgressIndicator(Modifier.size(22.dp), strokeWidth = 2.dp, color = MaterialTheme.colorScheme.onError)
                else Text("Deny", style = MaterialTheme.typography.titleMedium)
            }
        }
    }
}

@Composable
private fun DoneContent(s: SheetState.Done) {
    var go by remember { mutableStateOf(false) }
    LaunchedEffect(Unit) { go = true }
    val scale by animateFloatAsState(
        if (go) 1f else 0.3f,
        spring(dampingRatio = Spring.DampingRatioMediumBouncy, stiffness = Spring.StiffnessMediumLow),
        label = "done",
    )
    val color = if (s.approved) Success else MaterialTheme.colorScheme.error
    Column(
        Modifier.fillMaxWidth().padding(vertical = 24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        Box(
            Modifier.size(72.dp).scale(scale).clip(CircleShape).background(color.copy(alpha = 0.15f)),
            contentAlignment = Alignment.Center,
        ) {
            Icon(if (s.approved) Icons.Filled.Check else Icons.Filled.Block, null, tint = color, modifier = Modifier.size(40.dp))
        }
        Text(s.message, style = MaterialTheme.typography.titleLarge, textAlign = TextAlign.Center)
    }
}

@Composable
private fun Message(icon: androidx.compose.ui.graphics.vector.ImageVector, title: String, body: String, actions: @Composable () -> Unit) {
    Column(
        Modifier.fillMaxWidth().padding(vertical = 12.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Icon(icon, null, tint = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.size(36.dp))
        Text(title, style = MaterialTheme.typography.titleMedium)
        Text(body, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant, textAlign = TextAlign.Center)
        actions()
    }
}

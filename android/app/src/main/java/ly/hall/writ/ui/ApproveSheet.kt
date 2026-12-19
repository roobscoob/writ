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
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Block
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.ExpandLess
import androidx.compose.material.icons.filled.ExpandMore
import androidx.compose.material.icons.filled.Info
import androidx.compose.material3.Button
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
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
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

    fun approve(g: Grant) {
        state = SheetState.Review(g, busy = true)
        scope.launch {
            try {
                dismissKeyguard(activity)
                val (lease, _) = requestedLease(g)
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

    LaunchedEffect(grantId, mode) {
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
            modifier = Modifier.align(Alignment.BottomCenter),
        ) {
            Surface(
                shape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp),
                color = MaterialTheme.colorScheme.surfaceContainerLow,
                tonalElevation = 3.dp,
                modifier = Modifier.fillMaxWidth()
                    // Swallow taps so they don't reach the scrim.
                    .clickable(remember { MutableInteractionSource() }, indication = null) {},
            ) {
                Column(
                    Modifier.navigationBarsPadding().imePadding().padding(horizontal = 24.dp)
                        .padding(top = 12.dp, bottom = 20.dp),
                ) {
                    Box(
                        Modifier.align(Alignment.CenterHorizontally).width(32.dp).height(4.dp).clip(RoundedCornerShape(2.dp))
                            .background(MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = 0.4f)),
                    )
                    Spacer(Modifier.height(16.dp))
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
                                TextButton(onClick = onClose) { Text("Close") }
                            }
                            is SheetState.Gone -> Message(Icons.Filled.Info, "Nothing to decide", s.message) {
                                TextButton(onClick = onClose) { Text("Close") }
                            }
                            is SheetState.Review -> ReviewContent(
                                s,
                                onApprove = { approve(s.grant) },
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
private fun ReviewContent(s: SheetState.Review, onApprove: () -> Unit, onDeny: () -> Unit, onAdjust: () -> Unit) {
    val g = s.grant
    var reasonOpen by remember(g.id) { mutableStateOf(false) }
    val (lease, fellBack) = remember(g.id) { requestedLease(g) }
    val asked = parseTime(g.createdAt)
    Column(verticalArrangement = Arrangement.spacedBy(14.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            AgentAvatar(g.agent, 44.dp)
            Column(Modifier.weight(1f)) {
                Text(
                    "${g.agent} wants SSH access" + (asked?.let { " · ${it.relative()}" } ?: ""),
                    style = MaterialTheme.typography.labelLarge,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                Text(g.name, style = MaterialTheme.typography.titleLarge)
            }
        }
        MachineChips(g.requestedMachines)
        Text(
            if (fellBack) "The requested time has passed: this approves for ${humanSpan(FALLBACK_LEASE)}, until ${lease.clock()}."
            else "For ${humanSpan(Duration.between(Instant.now(), lease))}, until ${lease.clock()}",
            style = MaterialTheme.typography.bodyLarge,
            color = if (fellBack) MaterialTheme.colorScheme.tertiary else MaterialTheme.colorScheme.onSurface,
        )
        Column(
            Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).clickable { reasonOpen = !reasonOpen }
                .background(MaterialTheme.colorScheme.surfaceContainerHigh).padding(12.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("Why", style = MaterialTheme.typography.labelLarge, modifier = Modifier.weight(1f))
                Icon(if (reasonOpen) Icons.Filled.ExpandLess else Icons.Filled.ExpandMore, if (reasonOpen) "Less" else "More")
            }
            // Long reasons scroll inside the sheet rather than pushing the buttons off screen.
            val scroll = rememberScrollState()
            Box(if (reasonOpen) Modifier.heightIn(max = 240.dp).verticalScroll(scroll) else Modifier) {
                QuoteBlock(g.reason, maxLines = if (reasonOpen) Int.MAX_VALUE else 3)
            }
        }
        Text(
            "key ${g.publicKeyFingerprint}",
            style = MaterialTheme.typography.labelSmall,
            fontFamily = FontFamily.Monospace,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            maxLines = 1,
            overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
        )
        s.error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium) }
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            OutlinedButton(
                onClick = onDeny,
                enabled = !s.busy,
                modifier = Modifier.weight(1f).height(56.dp),
                colors = ButtonDefaults.outlinedButtonColors(contentColor = MaterialTheme.colorScheme.error),
            ) { Text("Deny", style = MaterialTheme.typography.titleMedium) }
            Button(
                onClick = onApprove,
                enabled = !s.busy,
                modifier = Modifier.weight(1.4f).height(56.dp),
            ) {
                if (s.busy) CircularProgressIndicator(Modifier.size(22.dp), strokeWidth = 2.dp, color = MaterialTheme.colorScheme.onPrimary)
                else Text("Approve", style = MaterialTheme.typography.titleMedium)
            }
        }
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(
                "It can extend this up to 7 days on its own; you'll be told.",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.weight(1f),
            )
            TextButton(onClick = onAdjust, enabled = !s.busy) { Text("Adjust…") }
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
                FilterChip(selected = reason == c, onClick = { reason = if (reason == c) "" else c }, label = { Text(c) })
            }
        }
        OutlinedTextField(
            reason, { reason = it },
            placeholder = { Text("Or type a reason") },
            modifier = Modifier.fillMaxWidth(),
            maxLines = 3,
        )
        s.error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium) }
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            OutlinedButton(onClick = onBack, enabled = !s.busy, modifier = Modifier.weight(1f).height(56.dp)) { Text("Back") }
            Button(
                onClick = { onDeny(reason.trim()) },
                enabled = !s.busy,
                modifier = Modifier.weight(1.4f).height(56.dp),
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

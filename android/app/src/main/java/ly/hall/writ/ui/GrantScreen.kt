package ly.hall.writ.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.ExpandLess
import androidx.compose.material.icons.filled.ExpandMore
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.Checkbox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import java.time.Duration
import java.time.Instant
import kotlinx.coroutines.launch
import ly.hall.writ.ApproveActivity
import ly.hall.writ.data.Grant
import ly.hall.writ.data.Prefs
import ly.hall.writ.data.Session
import ly.hall.writ.data.parseTime
import ly.hall.writ.notify.Notify
import ly.hall.writ.ssh.CertBuilder
import ly.hall.writ.ssh.SigningCancelled

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GrantScreen(prefs: Prefs, id: String, onSession: (String) -> Unit, onBack: () -> Unit) {
    val scope = rememberCoroutineScope()
    val context = LocalContext.current
    var grant by remember { mutableStateOf<Grant?>(null) }
    var sessions by remember { mutableStateOf<List<Session>>(emptyList()) }
    var error by remember { mutableStateOf<String?>(null) }
    var revoking by remember { mutableStateOf(false) }
    // The Adjust panel's choices; null until the user changes something.
    var adjusted by remember(id) { mutableStateOf<Adjusted?>(null) }
    var busy by remember { mutableStateOf(false) }

    fun load() {
        scope.launch {
            try {
                val g = prefs.api().grant(id)
                grant = g
                // Decided, here or elsewhere: nothing's waiting any more.
                if (g.state != "pending") Notify.cancel(context, g.id)
                sessions = if (g.certificate != null) prefs.api().sessions(id) else emptyList()
                error = null
            } catch (e: Exception) {
                error = e.message ?: e.toString()
            }
        }
    }
    LaunchedEffect(id) { load() }
    LifecycleEventEffect(Lifecycle.Event.ON_RESUME) { load() }

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(grant?.agent?.let { "Request from $it" } ?: "Request") },
                navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") } },
            )
        },
        bottomBar = {
            val g = grant ?: return@Scaffold
            when (g.state) {
                "pending", "lapsed" -> BottomBar {
                    OutlinedButton(
                        onClick = { context.startActivity(ApproveActivity.intent(context, g.id, ApproveActivity.MODE_DENY)) },
                        enabled = !busy,
                        modifier = Modifier.weight(1f).height(52.dp),
                        colors = ButtonDefaults.outlinedButtonColors(contentColor = MaterialTheme.colorScheme.error),
                    ) { Text("Deny") }
                    Button(
                        enabled = !busy && adjusted?.machines?.isEmpty() != true,
                        onClick = {
                            val a = adjusted
                            if (a == null) {
                                // As asked: the sheet's flow.
                                context.startActivity(ApproveActivity.intent(context, g.id, ApproveActivity.MODE_APPROVE))
                            } else {
                                busy = true
                                scope.launch {
                                    try {
                                        approveGrant(prefs, context as FragmentActivity, g, a.machines, a.until)
                                        Notify.cancel(context, g.id)
                                        adjusted = null
                                        load()
                                    } catch (e: SigningCancelled) {
                                        error = "Not approved: ${e.message}"
                                    } catch (e: Exception) {
                                        error = e.message ?: e.toString()
                                    } finally {
                                        busy = false
                                    }
                                }
                            }
                        },
                        modifier = Modifier.weight(1.4f).height(52.dp),
                    ) { Text(if (adjusted == null) "Approve" else "Approve adjusted") }
                }
                "active" -> BottomBar {
                    Button(
                        onClick = { revoking = true },
                        modifier = Modifier.weight(1f).height(52.dp),
                        colors = ButtonDefaults.buttonColors(
                            containerColor = MaterialTheme.colorScheme.error,
                            contentColor = MaterialTheme.colorScheme.onError,
                        ),
                    ) { Text("Revoke access now") }
                }
            }
        },
    ) { padding ->
        val g = grant
        if (g == null) {
            Column(Modifier.padding(padding).padding(16.dp)) {
                error?.let { Text(it, color = MaterialTheme.colorScheme.error) } ?: CircularProgressIndicator()
            }
            return@Scaffold
        }
        Column(
            Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Summary(g)
            error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            SelectionContainer { QuoteBlock(g.reason) }
            if (g.state == "pending" || g.state == "lapsed") {
                Adjust(g, onChange = { adjusted = it })
            }
            Details(g)
            if (g.certificate != null) {
                Text("Sessions", style = MaterialTheme.typography.titleMedium)
                if (sessions.isEmpty()) {
                    Text("None yet.", color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                sessions.forEach { s -> SessionRow(s) { onSession(s.id) } }
            }
        }
    }

    if (revoking) {
        grant?.let { g ->
            RevokeDialog(
                onDismiss = { revoking = false },
                onRevoke = { reason ->
                    scope.launch {
                        try {
                            grant = prefs.api().revoke(g.id, reason)
                            load()
                        } catch (e: Exception) {
                            error = e.message ?: e.toString()
                        } finally {
                            revoking = false
                        }
                    }
                },
            )
        }
    }
}

@Composable
private fun BottomBar(content: @Composable androidx.compose.foundation.layout.RowScope.() -> Unit) {
    Surface(tonalElevation = 3.dp, shadowElevation = 6.dp) {
        Row(
            Modifier.fillMaxWidth().navigationBarsPadding().padding(horizontal = 16.dp, vertical = 12.dp),
            horizontalArrangement = Arrangement.spacedBy(12.dp),
            content = content,
        )
    }
}

/** The request at a glance: who, what, where, and its state over time. */
@Composable
private fun Summary(g: Grant) {
    Card(
        Modifier.fillMaxWidth(),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerHigh),
    ) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                AgentAvatar(g.agent, 44.dp)
                Column(Modifier.weight(1f)) {
                    Text(g.agent, style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    Text(g.name, style = MaterialTheme.typography.titleLarge)
                }
                StateBadge(g.state)
            }
            MachineChips(g.machines ?: g.requestedMachines)
            Text(timeLine(g), style = MaterialTheme.typography.bodyMedium)
        }
    }
}

/** "asked 2m ago · wants it until 03:10", "ends in 23m (03:10)", "denied 3h ago"... */
fun timeLine(g: Grant, now: Instant = Instant.now(), compact: Boolean = false): String {
    val asked = parseTime(g.createdAt)
    val wanted = parseTime(g.requestedExpiresAt)
    val ends = parseTime(g.expiresAt)
    return when (g.state) {
        "pending" -> listOfNotNull(asked?.let { "asked ${it.relative(now)}" }, wanted?.takeUnless { compact }?.let { "wants it until ${it.clock()}" }).joinToString(" · ")
        "lapsed" -> "lapsed unanswered" + (wanted?.let { " ${it.relative(now)}" } ?: "")
        "active" -> listOfNotNull(
            ends?.let { "ends ${it.relative(now)} (${it.clock()})" },
            parseTime(g.extendableUntil)?.takeUnless { compact }?.let { "extendable to ${it.short()}" },
        ).joinToString(" · ")
        "expired" -> "ended" + (ends?.let { " ${it.relative(now)}" } ?: "")
        "denied" -> "denied" + (parseTime(g.decidedAt)?.let { " ${it.relative(now)}" } ?: "")
        "revoked" -> "revoked" + (parseTime(g.revokedAt)?.let { " ${it.relative(now)}" } ?: "")
        else -> g.state
    }
}

@Composable
private fun Details(g: Grant) {
    val rows = buildList {
        add("Asked" to "${machinesLabel(g.requestedMachines)} until ${parseTime(g.requestedExpiresAt)!!.short()}")
        add("Sent" to parseTime(g.createdAt)!!.let { "${it.short()} (${it.relative()})" })
        g.decidedAt?.let { add("Decided" to "${parseTime(it)!!.short()} by ${g.approver}") }
        if (g.machines != null && g.expiresAt != null) {
            val exp = parseTime(g.expiresAt)!!
            add("Granted" to "${machinesLabel(g.machines)} until ${exp.short()} (${exp.relative()})")
        }
        g.extendableUntil?.let { parseTime(it) }?.let { add("Extendable" to "until ${it.short()}, by the agent, without asking") }
        g.denyReason?.takeIf { it.isNotEmpty() }?.let { add("Denied" to it) }
        g.revokedAt?.let { add("Revoked" to "${parseTime(it)!!.short()} by ${g.revokedBy}: ${g.revokeReason.orEmpty()}") }
        add("Key" to g.publicKeyFingerprint)
        add("ID" to g.id)
    }
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        rows.forEach { (k, v) ->
            Row {
                Text(k, style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(0.27f))
                Text(v, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(0.73f))
            }
        }
    }
}

/** What the user chose in the Adjust panel. */
data class Adjusted(val machines: List<String>, val until: Instant)

private data class Preset(val label: String, val until: () -> Instant?)

/** Change the time or drop machines before approving; collapsed by default. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun Adjust(g: Grant, onChange: (Adjusted?) -> Unit) {
    var open by remember(g.id) { mutableStateOf(false) }
    val requested = parseTime(g.requestedExpiresAt)!!
    val presets = remember(g.id) {
        listOf(
            Preset("Until ${requested.clock()}") { requested.takeIf { it.isAfter(Instant.now().plusSeconds(60)) } },
            Preset("15m") { Instant.now().plus(Duration.ofMinutes(15)) },
            Preset("1h") { Instant.now().plus(Duration.ofHours(1)) },
            Preset("4h") { Instant.now().plus(Duration.ofHours(4)) },
            Preset("1d") { Instant.now().plus(Duration.ofDays(1)) },
        )
    }
    val first = if (presets[0].until() != null) 0 else 2
    var preset by remember(g.id) { mutableStateOf(first) }
    val chosen = remember(g.id) { mutableStateListOf<String>().apply { addAll(g.requestedMachines) } }

    fun report() {
        val changed = preset != first || chosen.toSet() != g.requestedMachines.toSet()
        val until = presets[preset].until()
        onChange(if (changed && until != null) Adjusted(chosen.toList(), until) else null)
    }

    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(horizontal = 16.dp, vertical = 4.dp)) {
            Row(
                Modifier.fillMaxWidth().clickable { open = !open }.padding(vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("Adjust time or machines", style = MaterialTheme.typography.titleSmall, modifier = Modifier.weight(1f))
                Icon(if (open) Icons.Filled.ExpandLess else Icons.Filled.ExpandMore, null)
            }
            AnimatedVisibility(open) {
                Column(Modifier.padding(bottom = 12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        presets.forEachIndexed { i, p ->
                            FilterChip(
                                selected = preset == i,
                                onClick = { preset = i; report() },
                                enabled = p.until() != null,
                                label = { Text(p.label) },
                            )
                        }
                    }
                    g.requestedMachines.forEach { m ->
                        Row(
                            Modifier.fillMaxWidth().clickable(enabled = m != "*") {
                                if (m in chosen) chosen.remove(m) else chosen.add(m)
                                report()
                            },
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Checkbox(checked = m in chosen, onCheckedChange = null, enabled = m != "*")
                            Text(if (m == "*") "All machines" else m, modifier = Modifier.padding(start = 8.dp))
                        }
                    }
                    Text(
                        "Approve then grants ${machinesLabel(CertBuilder.normalizeMachines(chosen.ifEmpty { listOf("*") }))}" +
                            (presets[preset].until()?.let { " until ${it.clock()}" } ?: "") +
                            ". The agent can extend it up to 7 days without asking; you'll be told each time.",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
        }
    }
}

@Composable
private fun RevokeDialog(onDismiss: () -> Unit, onRevoke: (String) -> Unit) {
    var reason by remember { mutableStateOf("") }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Revoke access?") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text("The agent is cut off at once, including anything it's running.")
                OutlinedTextField(reason, { reason = it }, label = { Text("Reason (the agent sees this)") }, modifier = Modifier.fillMaxWidth())
            }
        },
        confirmButton = {
            TextButton(onClick = { onRevoke(reason.trim()) }) { Text("Revoke", color = MaterialTheme.colorScheme.error) }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

@Composable
private fun SessionRow(s: Session, onClick: () -> Unit) {
    Card(Modifier.fillMaxWidth().clickable(onClick = onClick)) {
        Column(Modifier.padding(horizontal = 14.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Text(
                s.command ?: s.subsystem ?: "(no command)",
                fontFamily = FontFamily.Monospace,
                style = MaterialTheme.typography.bodyMedium,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                ExitBadge(running = s.endedAt == null, exitStatus = s.exitStatus, endReason = s.endReason)
                Text(
                    "${s.machine} · ${parseTime(s.startedAt)!!.relative()}",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1,
                )
            }
        }
    }
}

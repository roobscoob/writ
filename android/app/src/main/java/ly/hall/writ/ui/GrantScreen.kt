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
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.ui.semantics.Role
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
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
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
                title = { Text("Request details") },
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
                        modifier = Modifier.weight(1f).heightIn(min = 52.dp),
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
                        modifier = Modifier.weight(1.4f).heightIn(min = 52.dp),
                    ) { Text(if (adjusted == null) "Approve" else "Approve adjusted") }
                }
                "active" -> BottomBar {
                    Button(
                        onClick = { revoking = true },
                        modifier = Modifier.weight(1f).heightIn(min = 52.dp),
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
                error?.let {
                    Text(it, color = MaterialTheme.colorScheme.error)
                    TextButton(onClick = { error = null; load() }) { Text("Try again") }
                } ?: CircularProgressIndicator()
            }
            return@Scaffold
        }
        Column(
            Modifier.padding(padding).fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Summary(g)
            error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            if (g.reason.isNotBlank()) {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text("Reason from ${g.agent}", style = MaterialTheme.typography.titleMedium)
                    SelectionContainer { QuoteBlock(g.reason) }
                }
            }
            if (g.state == "pending" || g.state == "lapsed") {
                Adjust(g, onChange = { adjusted = it })
            }
            Details(g)
            if (g.certificate != null) {
                Text("Sessions", style = MaterialTheme.typography.titleMedium)
                if (sessions.isEmpty()) {
                    Text(if (g.state == "active") "No sessions yet." else "No sessions recorded.", color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                sessions.forEach { s -> SessionRow(s) { onSession(s.id) } }
            }
            TechnicalDetails(g)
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
        shape = MaterialTheme.shapes.extraLarge,
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainer),
    ) {
        Column(Modifier.padding(20.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                AgentAvatar(g.agent)
                Text(g.agent, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium)
                StateBadge(g.state)
            }
            Text(g.name, style = MaterialTheme.typography.titleLarge)
            MachineChips(g.machines ?: g.requestedMachines)
            if (g.state == "active" || g.state == "pending") {
                Text(timeLine(g).replaceFirstChar { it.uppercase() }, style = MaterialTheme.typography.bodyMedium)
            }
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
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Text("Activity", style = MaterialTheme.typography.titleMedium)
        ActivityEntry("Requested", g.createdAt,
            machinesLabel(g.requestedMachines) + (parseTime(g.requestedExpiresAt)?.let { " until ${it.clock()}" } ?: ""))
        if (g.state == "lapsed") ActivityEntry("Lapsed without a decision", g.requestedExpiresAt)
        g.decidedAt?.let { time ->
            val decision = if (g.state == "denied") "Denied" else "Approved"
            ActivityEntry(decision + (g.approver?.let { " by $it" } ?: ""), time, g.denyReason)
        }
        if (g.machines != null && g.machines != g.requestedMachines) {
            Text("Granted: ${machinesLabel(g.machines)}", style = MaterialTheme.typography.bodyMedium)
        }
        if (g.state == "expired") g.expiresAt?.let { ActivityEntry("Access ended", it) }
        g.revokedAt?.let { ActivityEntry("Revoked" + (g.revokedBy?.let { by -> " by $by" } ?: ""), it, g.revokeReason) }
    }
}

@Composable
private fun ActivityEntry(title: String, time: String, detail: String? = null) {
    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(title, Modifier.weight(1f), style = MaterialTheme.typography.titleSmall)
            Text(parseTime(time)?.short() ?: time, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        if (!detail.isNullOrBlank()) Text(detail, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
private fun TechnicalDetails(g: Grant) {
    var open by remember(g.id) { mutableStateOf(false) }
    Column {
        HorizontalDivider()
        Row(
            Modifier.fillMaxWidth().clickable { open = !open }.padding(vertical = 16.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("Technical details", Modifier.weight(1f), style = MaterialTheme.typography.titleSmall)
            Icon(if (open) Icons.Filled.ExpandLess else Icons.Filled.ExpandMore, if (open) "Collapse" else "Expand")
        }
        AnimatedVisibility(open) {
            SelectionContainer {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text("SSH key fingerprint", style = MaterialTheme.typography.labelLarge)
                    Text(g.publicKeyFingerprint, fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall)
                    Text("Request ID", style = MaterialTheme.typography.labelLarge)
                    Text(g.id, fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall)
                    g.expiresAt?.let { parseTime(it) }?.let { Text("Lease end: ${it.full()}", style = MaterialTheme.typography.bodySmall) }
                    g.extendableUntil?.let { parseTime(it) }?.let { Text("Extension limit: ${it.full()}", style = MaterialTheme.typography.bodySmall) }
                }
            }
        }
    }
}

/** What the user chose in the Adjust panel. */
data class Adjusted(val machines: List<String>, val until: Instant)

private data class Preset(val label: String, val until: () -> Instant?)

/** Change the time or drop machines before approving; shown immediately when arriving from Adjust access. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun Adjust(g: Grant, onChange: (Adjusted?) -> Unit) {
    var open by remember(g.id) { mutableStateOf(true) }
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
    val first = remember(g.id) { if (presets[0].until() != null) 0 else 2 }
    var selectedUntil by remember(g.id) { mutableStateOf(presets[first].until()) }
    LaunchedEffect(selectedUntil) {
        val end = selectedUntil ?: return@LaunchedEffect
        kotlinx.coroutines.delay(Duration.between(Instant.now(), end).toMillis().coerceAtLeast(0))
        selectedUntil = null
        onChange(Adjusted(emptyList(), end))
    }
    var preset by remember(g.id) { mutableIntStateOf(first) }
    val chosen = remember(g.id) { mutableStateListOf<String>().apply { addAll(g.requestedMachines) } }

    fun report() {
        val changed = preset != 0 || chosen.toSet() != g.requestedMachines.toSet()
        val until = selectedUntil
        onChange(when {
            chosen.isEmpty() || until == null -> Adjusted(emptyList(), until ?: requested)
            changed -> Adjusted(chosen.toList(), until)
            else -> null
        })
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
                                onClick = { preset = i; selectedUntil = p.until(); report() },
                                enabled = p.until() != null,
                                label = { Text(p.label) },
                            )
                        }
                    }
                    g.requestedMachines.forEach { m ->
                        Row(
                            Modifier.fillMaxWidth().heightIn(min = 48.dp).toggleable(
                                value = m in chosen, enabled = m != "*", role = Role.Checkbox,
                            ) { checked ->
                                if (checked) chosen.add(m) else chosen.remove(m)
                                report()
                            },
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Checkbox(checked = m in chosen, onCheckedChange = null, enabled = m != "*")
                            Text(if (m == "*") "All machines" else m, modifier = Modifier.padding(start = 8.dp))
                        }
                    }
                    if (chosen.isEmpty()) {
                        Text("Choose at least one machine to approve access.", color = MaterialTheme.colorScheme.error)
                    } else if (selectedUntil == null) {
                        Text("Choose a new end time.", color = MaterialTheme.colorScheme.error)
                    } else {
                        Text(
                            "Access to ${machinesLabel(CertBuilder.normalizeMachines(chosen))}" +
                                (selectedUntil?.let { " until ${it.clock()}" } ?: "") +
                                ". The agent can extend access up to 7 days without another approval. You’ll be notified.",
                            style = MaterialTheme.typography.bodyMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    }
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
    Card(onClick = onClick, modifier = Modifier.fillMaxWidth()) {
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

package ly.hall.writ.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Card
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
import androidx.compose.material3.Text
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
import androidx.compose.ui.unit.dp
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import java.time.Duration
import java.time.Instant
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import ly.hall.writ.data.Grant
import ly.hall.writ.data.Prefs
import ly.hall.writ.data.Session
import ly.hall.writ.data.parseTime
import ly.hall.writ.notify.Notify
import ly.hall.writ.ssh.CaKey
import ly.hall.writ.ssh.CertBuilder
import ly.hall.writ.ssh.SigningCancelled
import ly.hall.writ.ssh.SshPublicKey

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GrantScreen(prefs: Prefs, id: String, onSession: (String) -> Unit, onBack: () -> Unit) {
    val scope = rememberCoroutineScope()
    val context = LocalContext.current
    var grant by remember { mutableStateOf<Grant?>(null) }
    var sessions by remember { mutableStateOf<List<Session>>(emptyList()) }
    var error by remember { mutableStateOf<String?>(null) }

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
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Text(g.name, style = MaterialTheme.typography.headlineSmall, modifier = Modifier.weight(1f))
                StateBadge(g.state)
            }
            error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            Details(g)
            Card(Modifier.fillMaxWidth()) {
                SelectionContainer {
                    Text(g.reason, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(16.dp))
                }
            }
            when (g.state) {
                "pending", "lapsed" -> Decide(
                    prefs, g,
                    onDecided = { grant = it; Notify.cancel(context, it.id); load() },
                    onError = { error = it },
                )
                "active" -> Revoke(prefs, g, onRevoked = { grant = it; load() }, onError = { error = it })
            }
            if (g.certificate != null) {
                Text("Sessions", style = MaterialTheme.typography.titleMedium)
                if (sessions.isEmpty()) {
                    Text("None yet.", color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                sessions.forEach { s -> SessionRow(s) { onSession(s.id) } }
            }
        }
    }
}

@Composable
private fun Details(g: Grant) {
    val rows = buildList {
        add("Agent" to g.agent)
        add("Asked" to "${machinesLabel(g.requestedMachines)} until ${parseTime(g.requestedExpiresAt)!!.short()}")
        add("Sent" to parseTime(g.createdAt)!!.let { "${it.short()} (${it.relative()})" })
        add("Key" to g.publicKeyFingerprint)
        g.decidedAt?.let { add("Decided" to "${parseTime(it)!!.short()} by ${g.approver}") }
        if (g.machines != null && g.expiresAt != null) {
            val exp = parseTime(g.expiresAt)!!
            add("Granted" to "${machinesLabel(g.machines)} until ${exp.short()} (${exp.relative()})")
        }
        g.denyReason?.takeIf { it.isNotEmpty() }?.let { add("Denied" to it) }
        g.revokedAt?.let { add("Revoked" to "${parseTime(it)!!.short()} by ${g.revokedBy}: ${g.revokeReason.orEmpty()}") }
        add("ID" to g.id)
    }
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        rows.forEach { (k, v) ->
            Row {
                Text(k, style = MaterialTheme.typography.labelLarge, modifier = Modifier.weight(0.25f))
                Text(v, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(0.75f))
            }
        }
    }
}

private data class Preset(val label: String, val until: () -> Instant?)

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun Decide(prefs: Prefs, g: Grant, onDecided: (Grant) -> Unit, onError: (String) -> Unit) {
    val activity = LocalContext.current as FragmentActivity
    val scope = rememberCoroutineScope()
    val requested = parseTime(g.requestedExpiresAt)!!
    val presets = remember(g.id) {
        listOf(
            Preset("Until ${requested.short()}") { requested.takeIf { it.isAfter(Instant.now().plusSeconds(60)) } },
            Preset("15m") { Instant.now().plus(Duration.ofMinutes(15)) },
            Preset("1h") { Instant.now().plus(Duration.ofHours(1)) },
            Preset("4h") { Instant.now().plus(Duration.ofHours(4)) },
            Preset("1d") { Instant.now().plus(Duration.ofDays(1)) },
        )
    }
    var preset by remember(g.id) { mutableStateOf(if (presets[0].until() != null) 0 else 2) }
    val chosen = remember(g.id) { mutableStateListOf<String>().apply { addAll(g.requestedMachines) } }
    var denyReason by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }

    HorizontalDivider()
    Text("Approve", style = MaterialTheme.typography.titleMedium)
    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        presets.forEachIndexed { i, p ->
            FilterChip(
                selected = preset == i,
                onClick = { preset = i },
                enabled = p.until() != null,
                label = { Text(p.label) },
            )
        }
    }
    Column {
        g.requestedMachines.forEach { m ->
            Row(
                Modifier.fillMaxWidth().clickable(enabled = m != "*") {
                    if (m in chosen) chosen.remove(m) else chosen.add(m)
                },
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Checkbox(checked = m in chosen, onCheckedChange = null, enabled = m != "*")
                Text(if (m == "*") "All machines" else m, modifier = Modifier.padding(start = 8.dp))
            }
        }
    }
    Button(
        enabled = !busy && chosen.isNotEmpty(),
        modifier = Modifier.fillMaxWidth(),
        onClick = {
            val until = presets[preset].until() ?: return@Button onError("That expiry has passed; pick another.")
            busy = true
            scope.launch {
                try {
                    onDecided(approve(prefs, activity, g, chosen.toList(), until))
                } catch (e: SigningCancelled) {
                    onError("Not approved: ${e.message}")
                } catch (e: Exception) {
                    onError(e.message ?: e.toString())
                } finally {
                    busy = false
                }
            }
        },
    ) { Text("Approve ${machinesLabel(CertBuilder.normalizeMachines(chosen.ifEmpty { listOf("*") }))}") }

    HorizontalDivider()
    Text("Deny", style = MaterialTheme.typography.titleMedium)
    OutlinedTextField(
        denyReason, { denyReason = it },
        label = { Text("Reason (the agent sees this)") },
        modifier = Modifier.fillMaxWidth(),
        minLines = 2,
    )
    OutlinedButton(
        enabled = !busy,
        modifier = Modifier.fillMaxWidth(),
        colors = ButtonDefaults.outlinedButtonColors(contentColor = MaterialTheme.colorScheme.error),
        onClick = {
            busy = true
            scope.launch {
                try {
                    onDecided(prefs.api().deny(g.id, denyReason.trim()))
                } catch (e: Exception) {
                    onError(e.message ?: e.toString())
                } finally {
                    busy = false
                }
            }
        },
    ) { Text("Deny") }
}

/** Builds the certificate, has the user confirm, signs it on the phone, and sends it. */
private suspend fun approve(
    prefs: Prefs,
    activity: FragmentActivity,
    g: Grant,
    machines: List<String>,
    until: Instant,
): Grant {
    val now = Instant.now().epochSecond
    val unsigned = withContext(Dispatchers.Default) {
        CertBuilder.build(
            agentKey = SshPublicKey.parse(g.publicKey),
            caKey = CaKey.publicKey(),
            terms = CertBuilder.Terms(
                grantId = g.id,
                serial = g.serial,
                machines = machines,
                validAfter = now - CertBuilder.BACKDATE_SECONDS,
                validBefore = until.epochSecond,
            ),
        )
    }
    val signature = CaKey.sign(
        activity,
        title = "Approve ${g.agent}'s request",
        subtitle = "${machinesLabel(CertBuilder.normalizeMachines(machines))} until ${until.short()}",
        data = unsigned.tbs,
    )
    return prefs.api().approve(g.id, unsigned.finish(signature))
}

@Composable
private fun Revoke(prefs: Prefs, g: Grant, onRevoked: (Grant) -> Unit, onError: (String) -> Unit) {
    val scope = rememberCoroutineScope()
    var reason by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    HorizontalDivider()
    OutlinedTextField(
        reason, { reason = it },
        label = { Text("Reason (the agent sees this)") },
        modifier = Modifier.fillMaxWidth(),
    )
    Button(
        enabled = !busy,
        modifier = Modifier.fillMaxWidth(),
        colors = ButtonDefaults.buttonColors(
            containerColor = MaterialTheme.colorScheme.error,
            contentColor = MaterialTheme.colorScheme.onError,
        ),
        onClick = {
            busy = true
            scope.launch {
                try {
                    onRevoked(prefs.api().revoke(g.id, reason.trim()))
                } catch (e: Exception) {
                    onError(e.message ?: e.toString())
                } finally {
                    busy = false
                }
            }
        },
    ) { Text("Revoke access now") }
}

@Composable
private fun SessionRow(s: Session, onClick: () -> Unit) {
    Card(Modifier.fillMaxWidth().clickable(onClick = onClick)) {
        Column(Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(
                s.command ?: s.subsystem ?: "(no command)",
                fontFamily = FontFamily.Monospace,
                style = MaterialTheme.typography.bodyMedium,
                maxLines = 3,
            )
            val status = when {
                s.endedAt == null -> "running"
                s.exitStatus != null -> "exit ${s.exitStatus}"
                else -> s.endReason ?: "ended"
            }
            Text(
                "${s.machine} · ${parseTime(s.startedAt)!!.full()} · $status",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

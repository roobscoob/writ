package ly.hall.writ.ui

import android.content.Intent
import android.net.Uri
import android.provider.Settings
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.History
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material.icons.filled.NotificationsActive
import androidx.compose.material.icons.filled.VerifiedUser
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.PrimaryTabRow
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Tab
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import java.security.MessageDigest
import java.util.Base64
import kotlinx.coroutines.launch
import ly.hall.writ.ApproveActivity
import ly.hall.writ.data.Grant
import ly.hall.writ.data.Prefs
import ly.hall.writ.notify.Notify
import ly.hall.writ.ssh.CaKey

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GrantsScreen(prefs: Prefs, onOpen: (String) -> Unit, onUnpaired: () -> Unit) {
    val scope = rememberCoroutineScope()
    val context = LocalContext.current
    var tab by remember { mutableIntStateOf(0) }
    var grants by remember { mutableStateOf<List<Grant>?>(null) }
    var refreshing by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    var menu by remember { mutableStateOf(false) }
    var showCa by remember { mutableStateOf(false) }
    var fullScreenOk by remember { mutableStateOf(true) }
    var overlayOk by remember { mutableStateOf(true) }
    var bannerDismissed by remember { mutableStateOf(prefs.fullScreenBannerDismissed) }

    fun refresh() {
        fullScreenOk = Notify.canUseFullScreen(context)
        overlayOk = Notify.canPopUp(context)
        scope.launch {
            refreshing = true
            try {
                val fetched = prefs.api().grants(all = tab == 1)
                grants = fetched
                Notify.sync(context, fetched)
                error = null
            } catch (e: Exception) {
                error = e.message ?: e.toString()
            } finally {
                refreshing = false
            }
        }
    }
    LaunchedEffect(tab) { refresh() }
    LifecycleEventEffect(Lifecycle.Event.ON_RESUME) { refresh() }

    fun sheet(g: Grant, mode: String) = context.startActivity(ApproveActivity.intent(context, g.id, mode))

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text("writ") },
                actions = {
                    IconButton(onClick = { menu = true }) { Icon(Icons.Filled.MoreVert, "Menu") }
                    DropdownMenu(menu, { menu = false }) {
                        DropdownMenuItem(text = { Text("CA key") }, onClick = { menu = false; showCa = true })
                        DropdownMenuItem(text = { Text("Unpair") }, onClick = {
                            menu = false
                            prefs.clear()
                            onUnpaired()
                        })
                    }
                },
            )
        },
    ) { padding ->
        Column(Modifier.padding(padding)) {
            PrimaryTabRow(selectedTabIndex = tab) {
                Tab(tab == 0, { tab = 0 }, text = { Text("Open") })
                Tab(tab == 1, { tab = 1 }, text = { Text("History") })
            }
            PullToRefreshBox(isRefreshing = refreshing, onRefresh = ::refresh, modifier = Modifier.fillMaxSize()) {
                LazyColumn(
                    Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(16.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    if ((!fullScreenOk || !overlayOk) && !bannerDismissed) {
                        item {
                            PopUpBanner(
                                overlayOk = overlayOk,
                                fullScreenOk = fullScreenOk,
                                onAllowOverlay = {
                                    context.startActivity(
                                        Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION, Uri.parse("package:${context.packageName}")),
                                    )
                                },
                                onAllowFullScreen = {
                                    context.startActivity(
                                        Intent(Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT, Uri.parse("package:${context.packageName}")),
                                    )
                                },
                                onDismiss = { bannerDismissed = true; prefs.fullScreenBannerDismissed = true },
                            )
                        }
                    }
                    error?.let { item { Text(it, color = MaterialTheme.colorScheme.error) } }
                    val list = grants
                    if (tab == 0 && list != null) {
                        val waiting = list.filter { it.state == "pending" }
                        val active = list.filter { it.state == "active" }
                        if (waiting.isEmpty() && active.isEmpty()) {
                            item { Empty(Icons.Filled.VerifiedUser, "All clear", "No agent is waiting on you, and none has access right now.") }
                        }
                        if (waiting.isNotEmpty()) {
                            item { SectionHeader("Waiting on you", waiting.size) }
                            items(waiting, key = { it.id }) { g ->
                                GrantCard(g, onClick = { onOpen(g.id) }, onApprove = { sheet(g, ApproveActivity.MODE_APPROVE) }, onDeny = { sheet(g, ApproveActivity.MODE_DENY) })
                            }
                        }
                        if (active.isNotEmpty()) {
                            item { SectionHeader("Active", active.size) }
                            items(active, key = { it.id }) { g -> GrantCard(g, onClick = { onOpen(g.id) }) }
                        }
                    }
                    if (tab == 1 && list != null) {
                        if (list.isEmpty()) {
                            item { Empty(Icons.Filled.History, "No history yet", "Requests from agents, and what became of them, show up here.") }
                        }
                        items(list, key = { it.id }) { g -> GrantCard(g, onClick = { onOpen(g.id) }) }
                    }
                }
            }
        }
    }

    if (showCa) {
        val ca = remember { runCatching { CaKey.publicKey() }.getOrNull() }
        AlertDialog(
            onDismissRequest = { showCa = false },
            confirmButton = { TextButton(onClick = { showCa = false }) { Text("Close") } },
            title = { Text("CA key") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text("Approver: ${prefs.approver}\nServer: ${prefs.serverUrl}")
                    Text("Outposts trust certificates signed by this key:")
                    Text(
                        ca?.let { fingerprint(it.blob) } ?: "no key",
                        fontFamily = FontFamily.Monospace,
                        style = MaterialTheme.typography.bodySmall,
                    )
                }
            },
        )
    }
}

fun fingerprint(blob: ByteArray): String =
    "SHA256:" + Base64.getEncoder().withoutPadding().encodeToString(MessageDigest.getInstance("SHA-256").digest(blob))

@Composable
private fun SectionHeader(title: String, count: Int) {
    Text(
        "$title · $count",
        style = MaterialTheme.typography.titleSmall,
        color = MaterialTheme.colorScheme.primary,
        modifier = Modifier.padding(top = 4.dp),
    )
}

@Composable
private fun GrantCard(g: Grant, onClick: () -> Unit, onApprove: (() -> Unit)? = null, onDeny: (() -> Unit)? = null) {
    val waiting = g.state == "pending"
    Card(
        Modifier.fillMaxWidth().clickable(onClick = onClick),
        colors = CardDefaults.cardColors(
            containerColor = if (waiting) MaterialTheme.colorScheme.secondaryContainer.copy(alpha = 0.55f)
            else MaterialTheme.colorScheme.surfaceContainerHigh,
        ),
    ) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                AgentAvatar(g.agent)
                Column(Modifier.weight(1f)) {
                    Text(
                        g.name,
                        style = MaterialTheme.typography.titleMedium,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                    Text(
                        "${g.agent} · ${timeLine(g, compact = true)}",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                StateBadge(g.state)
            }
            MachineChips(g.machines ?: g.requestedMachines)
            if (onApprove != null && onDeny != null) {
                Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    OutlinedButton(
                        onClick = onDeny,
                        modifier = Modifier.weight(1f).height(44.dp),
                        colors = ButtonDefaults.outlinedButtonColors(contentColor = MaterialTheme.colorScheme.error),
                    ) { Text("Deny") }
                    Button(onClick = onApprove, modifier = Modifier.weight(1.4f).height(44.dp)) { Text("Approve") }
                }
            }
        }
    }
}

@Composable
private fun PopUpBanner(
    overlayOk: Boolean,
    fullScreenOk: Boolean,
    onAllowOverlay: () -> Unit,
    onAllowFullScreen: () -> Unit,
    onDismiss: () -> Unit,
) {
    Card(
        Modifier.fillMaxWidth(),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.tertiaryContainer),
    ) {
        Row(Modifier.padding(start = 16.dp, top = 12.dp, bottom = 8.dp, end = 4.dp), verticalAlignment = Alignment.Top) {
            Icon(Icons.Filled.NotificationsActive, null, modifier = Modifier.padding(top = 2.dp).size(20.dp))
            Column(Modifier.weight(1f).padding(start = 12.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text("Pop requests up", style = MaterialTheme.typography.titleSmall)
                Text(
                    "Let a new request come up in front of you, whatever you're doing, so an agent isn't left waiting.",
                    style = MaterialTheme.typography.bodySmall,
                )
                if (!overlayOk) {
                    TextButton(onClick = onAllowOverlay, contentPadding = PaddingValues(0.dp)) { Text("Allow over other apps") }
                }
                if (!fullScreenOk) {
                    TextButton(onClick = onAllowFullScreen, contentPadding = PaddingValues(0.dp)) { Text("Allow on the lock screen") }
                }
            }
            IconButton(onClick = onDismiss) { Icon(Icons.Filled.Close, "Dismiss") }
        }
    }
}

@Composable
private fun Empty(icon: ImageVector, title: String, body: String) {
    Box(Modifier.fillMaxWidth().padding(top = 56.dp), contentAlignment = Alignment.Center) {
        Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Icon(icon, null, tint = MaterialTheme.colorScheme.primary, modifier = Modifier.size(48.dp))
            Text(title, style = MaterialTheme.typography.titleMedium)
            Text(
                body,
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                textAlign = TextAlign.Center,
                modifier = Modifier.padding(horizontal = 32.dp),
            )
        }
    }
}

@Composable
fun Centered(content: @Composable () -> Unit) {
    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { content() }
}

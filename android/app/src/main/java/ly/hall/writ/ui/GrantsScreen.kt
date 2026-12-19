package ly.hall.writ.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Card
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.PrimaryTabRow
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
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
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import java.security.MessageDigest
import java.util.Base64
import kotlinx.coroutines.launch
import ly.hall.writ.data.Grant
import ly.hall.writ.data.Prefs
import ly.hall.writ.notify.Notify
import ly.hall.writ.data.parseTime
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

    fun refresh() {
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
                    error?.let { item { Text(it, color = MaterialTheme.colorScheme.error) } }
                    val list = grants
                    if (list != null && list.isEmpty()) {
                        item {
                            Text(
                                if (tab == 0) "Nothing waiting and no access live." else "No grants yet.",
                                style = MaterialTheme.typography.bodyMedium,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                modifier = Modifier.padding(top = 32.dp),
                            )
                        }
                    }
                    items(list.orEmpty(), key = { it.id }) { g -> GrantCard(g) { onOpen(g.id) } }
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
fun StateBadge(state: String) {
    val (bg, fg) = stateColor(state)
    Surface(color = bg, contentColor = fg, shape = MaterialTheme.shapes.small) {
        Text(state, style = MaterialTheme.typography.labelMedium, modifier = Modifier.padding(horizontal = 8.dp, vertical = 2.dp))
    }
}

@Composable
private fun GrantCard(g: Grant, onClick: () -> Unit) {
    val machines = g.machines ?: g.requestedMachines
    val until = parseTime(g.expiresAt ?: g.requestedExpiresAt)
    Card(Modifier.fillMaxWidth().clickable(onClick = onClick)) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    g.name,
                    style = MaterialTheme.typography.titleMedium,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                Spacer(Modifier.width(8.dp))
                StateBadge(g.state)
            }
            Text(
                "${g.agent} · ${machinesLabel(machines)}" + (until?.let { " · until ${it.short()}" } ?: ""),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

@Composable
fun Centered(content: @Composable () -> Unit) {
    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { content() }
}

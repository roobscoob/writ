package ly.hall.writ.ui

import android.content.Intent
import android.os.Build
import android.provider.Settings
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.ui.platform.LocalDensity
import java.time.Duration
import kotlinx.coroutines.delay
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.History
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material.icons.filled.NotificationsActive
import androidx.compose.material.icons.filled.VerifiedUser
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.net.toUri
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import java.security.MessageDigest
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Base64
import kotlinx.coroutines.CancellationException
import ly.hall.writ.ApproveActivity
import ly.hall.writ.data.Grant
import ly.hall.writ.data.Prefs
import ly.hall.writ.data.parseTime
import ly.hall.writ.notify.Notify
import ly.hall.writ.ssh.CaKey

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GrantsScreen(prefs: Prefs, onOpen: (String) -> Unit, onUnpaired: () -> Unit) {
    val context = LocalContext.current
    var history by rememberSaveable { mutableStateOf(false) }
    BackHandler(history) { history = false }
    var checked by remember { mutableStateOf<Instant?>(null) }
    val openScroll = rememberLazyListState()
    val historyScroll = rememberLazyListState()
    val sideScroll = rememberLazyListState()
    var grants by remember { mutableStateOf<List<Grant>?>(null) }
    var refreshing by remember { mutableStateOf(true) }
    var error by remember { mutableStateOf<String?>(null) }
    var revision by remember { mutableIntStateOf(0) }
    var confirmUnpair by remember { mutableStateOf(false) }
    var menu by remember { mutableStateOf(false) }
    var showCa by remember { mutableStateOf(false) }
    var fullScreenOk by remember { mutableStateOf(true) }
    var overlayOk by remember { mutableStateOf(true) }
    var bannerDismissed by remember { mutableStateOf(prefs.fullScreenBannerDismissed) }

    fun refresh() { revision++ }
    LifecycleEventEffect(Lifecycle.Event.ON_RESUME) { refresh() }
    LaunchedEffect(revision) {
        fullScreenOk = Notify.canUseFullScreen(context)
        overlayOk = Notify.canPopUp(context)
        refreshing = true
        try {
            val fetched = prefs.api().grants(all = true)
            checked = Instant.now()
            error = null
            grants = fetched
            Notify.sync(context, fetched)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = e.message ?: e.toString()
        } finally {
            refreshing = false
        }
    }

    fun review(g: Grant) = context.startActivity(ApproveActivity.intent(context, g.id))

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(if (history) "Request history" else "writ", fontWeight = FontWeight.SemiBold) },
                navigationIcon = {
                    if (history) IconButton(onClick = { history = false }) {
                        Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back")
                    }
                },
                actions = {
                    if (!history) IconButton(onClick = { history = true }) { Icon(Icons.Filled.History, "Request history") }
                    IconButton(onClick = { menu = true }) { Icon(Icons.Filled.MoreVert, "Menu") }
                    DropdownMenu(menu, { menu = false }) {
                        DropdownMenuItem(text = { Text("CA key") }, onClick = { menu = false; showCa = true })
                        DropdownMenuItem(text = { Text("Unpair") }, onClick = {
                            menu = false
                            confirmUnpair = true
                        })
                    }
                },
            )
        },
    ) { padding ->
        Column(Modifier.padding(padding), horizontalAlignment = Alignment.CenterHorizontally) {
            PullToRefreshBox(isRefreshing = refreshing, onRefresh = ::refresh, modifier = Modifier.widthIn(max = 1080.dp).fillMaxSize()) {
                val list = grants
                val recent = remember(list) {
                    list.orEmpty().filterNot { it.state == "pending" || it.state == "active" }.take(4)
                }
                val secondary: LazyListScope.() -> Unit = {
                    if (recent.isNotEmpty()) {
                        item {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text("Recent requests", Modifier.weight(1f), style = MaterialTheme.typography.titleMedium)
                                TextButton(onClick = { history = true }) { Text("See all") }
                            }
                        }
                        items(recent, key = { it.id }) { g -> HistoryRow(g) { onOpen(g.id) } }
                    }
                    if (!history && (!fullScreenOk || !overlayOk) && !bannerDismissed) {
                        item {
                            PopUpBanner(
                                overlayOk = overlayOk,
                                fullScreenOk = fullScreenOk,
                                onAllowOverlay = {
                                    val app = "package:${context.packageName}".toUri()
                                    context.startActivity(Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION, app))
                                },
                                onAllowFullScreen = {
                                    if (Build.VERSION.SDK_INT >= 34) {
                                        val app = "package:${context.packageName}".toUri()
                                        context.startActivity(Intent(Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT, app))
                                    }
                                },
                                onDismiss = { bannerDismissed = true; prefs.fullScreenBannerDismissed = true },
                            )
                        }
                    }
                }
                BoxWithConstraints(Modifier.fillMaxSize(), contentAlignment = Alignment.TopCenter) {
                    val split = !history && recent.isNotEmpty() && maxWidth >= 720.dp * LocalDensity.current.fontScale.coerceAtLeast(1f)
                    Row(Modifier.widthIn(max = if (split) 1080.dp else 680.dp).fillMaxSize()) {
                        LazyColumn(
                            Modifier.weight(1f),
                            state = if (!history) openScroll else historyScroll,
                            contentPadding = PaddingValues(16.dp),
                            verticalArrangement = Arrangement.spacedBy(12.dp),
                        ) {
                            error?.let { message ->
                                item {
                                    Card(colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.errorContainer)) {
                                        Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                                            Text(if (grants == null) "Couldn’t load requests" else "Couldn’t refresh. Results may be outdated.", style = MaterialTheme.typography.titleSmall)
                                            Text(message, style = MaterialTheme.typography.bodySmall)
                                            OutlinedButton(onClick = ::refresh) { Text("Try again") }
                                        }
                                    }
                                }
                            }
                            if (!history && list != null) {
                                val waiting = list.filter { it.state == "pending" }
                                val active = list.filter { it.state == "active" }
                                if (waiting.isEmpty() && active.isEmpty() && error == null) {
                                    item { AllClear(checked?.clock()) }
                                }
                                if (waiting.isNotEmpty()) {
                                    item { SectionHeader("Needs your review", waiting.size) }
                                    items(waiting, key = { it.id }) { g -> GrantCard(g) { review(g) } }
                                }
                                if (active.isNotEmpty()) {
                                    item { SectionHeader("Active access", active.size) }
                                    items(active, key = { it.id }) { g -> GrantCard(g) { onOpen(g.id) } }
                                }
                            }
                            if (history && list != null) {
                                if (list.isEmpty() && error == null) {
                                    item { Empty(Icons.Filled.History, "No history yet", "Agent requests will appear here.") }
                                }
                                val zone = ZoneId.systemDefault()
                                val today = LocalDate.now(zone)
                                val dateFormat = DateTimeFormatter.ofPattern("MMM d, yyyy")
                                list.groupBy { parseTime(it.createdAt)?.atZone(zone)?.toLocalDate() }.forEach { (day, requests) ->
                                    item {
                                        val label = when (day) {
                                            today -> "Today"
                                            today.minusDays(1) -> "Yesterday"
                                            null -> "Earlier"
                                            else -> day.format(dateFormat)
                                        }
                                        Text(label, Modifier.padding(vertical = 4.dp), style = MaterialTheme.typography.titleMedium)
                                    }
                                    items(requests, key = { it.id }) { g -> HistoryRow(g, grouped = true) { onOpen(g.id) } }
                                }
                            }
                            if (!history && !split) secondary()
                        }
                        if (split) {
                            LazyColumn(
                                Modifier.weight(1f), state = sideScroll,
                                contentPadding = PaddingValues(16.dp),
                                verticalArrangement = Arrangement.spacedBy(12.dp),
                                content = secondary,
                            )
                        }
                    }
                }
            }
        }
    }

    if (confirmUnpair) {
        AlertDialog(
            onDismissRequest = { confirmUnpair = false },
            title = { Text("Unpair this phone?") },
            text = { Text("You’ll need a new pairing code to approve requests from ${prefs.serverUrl} again.") },
            confirmButton = {
                TextButton(onClick = {
                    confirmUnpair = false
                    prefs.clear()
                    onUnpaired()
                }) { Text("Unpair", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { confirmUnpair = false }) { Text("Cancel") } },
        )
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
private fun AllClear(checked: String?) {
    val colors = MaterialTheme.colorScheme
    Column(
        Modifier.fillMaxWidth().padding(vertical = 24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Box(Modifier.size(144.dp), contentAlignment = Alignment.Center) {
            Canvas(Modifier.fillMaxSize()) {
                val radius = size.minDimension / 2
                drawCircle(colors.primary.copy(alpha = 0.09f), radius, style = Stroke(1.dp.toPx()))
                drawCircle(colors.primary.copy(alpha = 0.17f), radius * 0.8f, style = Stroke(1.dp.toPx()))
                drawCircle(colors.primary.copy(alpha = 0.12f), radius * 0.61f)
            }
            Icon(Icons.Filled.VerifiedUser, null, Modifier.size(48.dp), tint = colors.primary)
        }
        Text("All clear", style = MaterialTheme.typography.headlineMedium, fontWeight = FontWeight.SemiBold)
        Text("No pending requests or active access.", textAlign = TextAlign.Center, color = colors.onSurfaceVariant)
        if (checked != null) Text("Checked at $checked", style = MaterialTheme.typography.labelMedium, color = colors.onSurfaceVariant)
    }
}

@Composable
private fun SectionHeader(title: String, count: Int) {
    Row(Modifier.heightIn(min = 48.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(if (count > 1) "$title · $count" else title, style = MaterialTheme.typography.titleLarge)
    }
}

@Composable
private fun HistoryRow(g: Grant, grouped: Boolean = false, onClick: () -> Unit) {
    Surface(onClick = onClick, shape = MaterialTheme.shapes.large, color = MaterialTheme.colorScheme.surfaceContainerLow) {
        Row(Modifier.fillMaxWidth().padding(14.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            AgentAvatar(g.agent, 36.dp)
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                Text(g.name, style = MaterialTheme.typography.titleSmall, maxLines = 2, overflow = TextOverflow.Ellipsis)
                Text(
                    listOfNotNull(g.agent, parseTime(g.createdAt)?.let { if (grouped) it.timeOnly() else it.clock() }).joinToString(" · "),
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            StateBadge(g.state)
        }
    }
}

@Composable
private fun GrantCard(g: Grant, onClick: () -> Unit) {
    val waiting = g.state == "pending"
    val colors = MaterialTheme.colorScheme
    Card(
        onClick = onClick,
        modifier = Modifier.fillMaxWidth(),
        shape = MaterialTheme.shapes.extraLarge,
        colors = CardDefaults.cardColors(containerColor = colors.surfaceContainer),
    ) {
        Column(Modifier.padding(20.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                AgentAvatar(g.agent)
                Column(Modifier.weight(1f)) {
                    Text(g.agent, style = MaterialTheme.typography.titleMedium)
                    Text(g.name, style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
                }
            }
            if (waiting && g.reason.isNotBlank()) QuoteBlock(g.reason, maxLines = 4)
            MachineChips(g.machines ?: g.requestedMachines)
            if (waiting) {
                val (lease, fallback) = requestedLease(g)
                Text(
                    if (fallback) "Review a new duration: ${humanSpan(FALLBACK_LEASE)}"
                    else "Requested until ${lease.clock()}",
                    style = MaterialTheme.typography.labelLarge,
                )
                Button(onClick = onClick, modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) { Text("Review request") }
            } else {
                LeaseCountdown(g)
                OutlinedButton(onClick = onClick, modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
                    Text("Manage access")
                }
            }
        }
    }
}

@Composable
private fun LeaseCountdown(g: Grant) {
    val end = parseTime(g.expiresAt) ?: return
    val start = parseTime(g.decidedAt) ?: parseTime(g.validAfter)
    var now by remember(end) { mutableStateOf(Instant.now()) }
    LaunchedEffect(end) {
        while (now.isBefore(end)) {
            delay(Duration.between(now, end).toMillis().coerceIn(1L, 15_000L))
            now = Instant.now()
        }
    }
    val left = Duration.between(now, end)
    val remaining = when {
        !now.isBefore(end) -> "End time reached · Refresh to check access"
        left.toMinutes() < 1 -> "Less than a minute left"
        else -> "${humanSpan(left)} left · Until ${end.clock()}"
    }
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(remaining, style = MaterialTheme.typography.titleSmall)
        if (start != null && start < end) {
            val fraction = (left.toMillis().toFloat() / Duration.between(start, end).toMillis()).coerceIn(0f, 1f)
            LinearProgressIndicator(progress = { fraction }, modifier = Modifier.fillMaxWidth().height(6.dp))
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
                Text("Request alerts", style = MaterialTheme.typography.titleSmall)
                Text(
                    "Show new requests over other apps or on your lock screen.",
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

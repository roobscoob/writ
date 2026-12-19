package ly.hall.writ.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import ly.hall.writ.data.Event
import ly.hall.writ.data.Prefs
import ly.hall.writ.data.Session
import ly.hall.writ.data.parseTime

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SessionScreen(prefs: Prefs, id: String, onBack: () -> Unit) {
    var session by remember { mutableStateOf<Session?>(null) }
    val events = remember { mutableStateListOf<Event>() }
    var error by remember { mutableStateOf<String?>(null) }
    val listState = rememberLazyListState()

    // Load the session, then tail its events until it has ended and they're
    // all in.
    LaunchedEffect(id) {
        val api = prefs.api()
        var after = 0L
        while (true) {
            try {
                if (session == null) session = api.session(id)
                val batch = api.events(id, after, 30)
                events.addAll(batch.events)
                batch.events.lastOrNull()?.let { after = it.seq }
                error = null
                if (batch.ended && batch.events.isEmpty()) {
                    session = api.session(id)
                    break
                }
            } catch (e: Exception) {
                error = e.message ?: e.toString()
                delay(5000)
            }
        }
    }
    LaunchedEffect(events.size) {
        if (events.isNotEmpty()) listState.animateScrollToItem(events.size - 1)
    }

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(session?.machine ?: "Session") },
                navigationIcon = { IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, "Back") } },
            )
        },
    ) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            val s = session
            Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                SelectionContainer {
                    Text(
                        s?.command ?: s?.subsystem ?: "",
                        fontFamily = FontFamily.Monospace,
                        style = MaterialTheme.typography.titleSmall,
                    )
                }
                if (s != null) {
                    val status = when {
                        s.endedAt == null -> "running"
                        s.exitStatus != null -> "exited ${s.exitStatus}"
                        else -> "ended"
                    } + (s.endReason?.takeIf { it.isNotEmpty() }?.let { " · $it" } ?: "")
                    Text(
                        "started ${parseTime(s.startedAt)!!.full()} · $status · from ${s.clientAddr}",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
                error?.let { Text(it, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall) }
            }
            Transcript(events, listState)
        }
    }
}

@Composable
private fun Transcript(events: List<Event>, listState: androidx.compose.foundation.lazy.LazyListState) {
    val dark = MaterialTheme.colorScheme.surfaceContainerHighest
    val onDark = MaterialTheme.colorScheme.onSurface
    val stderr = Color(0xFFE5484D)
    SelectionContainer(Modifier.fillMaxSize()) {
        LazyColumn(
            state = listState,
            modifier = Modifier
                .fillMaxSize()
                .background(dark)
                .padding(12.dp),
        ) {
            if (events.isEmpty()) {
                item { Text("(no output yet)", color = onDark.copy(alpha = 0.5f), fontFamily = FontFamily.Monospace) }
            }
            items(events, key = { it.seq }) { e ->
                val text = String(e.bytes(), Charsets.UTF_8).trimEnd('\n')
                Text(
                    text = if (e.kind == "stdin") "› $text" else text,
                    fontFamily = FontFamily.Monospace,
                    fontStyle = if (e.kind == "note") FontStyle.Italic else FontStyle.Normal,
                    style = MaterialTheme.typography.bodySmall,
                    color = when (e.kind) {
                        "stderr" -> stderr
                        "stdin" -> onDark.copy(alpha = 0.5f)
                        "note" -> MaterialTheme.colorScheme.tertiary
                        else -> onDark
                    },
                )
            }
        }
    }
}

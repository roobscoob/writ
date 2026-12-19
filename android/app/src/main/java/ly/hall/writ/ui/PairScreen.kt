package ly.hall.writ.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import ly.hall.writ.data.Api
import ly.hall.writ.data.Prefs
import ly.hall.writ.notify.Notify
import ly.hall.writ.ssh.CaKey

const val DEFAULT_SERVER = "https://writ.tailc38f.ts.net"

@Composable
fun PairScreen(prefs: Prefs, onPaired: () -> Unit) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var server by remember { mutableStateOf(prefs.serverUrl ?: DEFAULT_SERVER) }
    var code by remember { mutableStateOf("") }
    var status by remember { mutableStateOf<String?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    val busy = status != null

    // A Surface, as the other screens get from Scaffold, for the theme's
    // background and text colours.
    Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.background) {
        Column(
            Modifier.fillMaxSize().safeDrawingPadding().imePadding().padding(24.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Text("writ", style = MaterialTheme.typography.displaySmall)
            Text(
                "Pair this phone as an approver. It makes a CA key that never leaves the phone and signs " +
                    "only after you confirm with your fingerprint or PIN. Get a code with " +
                    "`writ-server approver pair <name>`.",
                style = MaterialTheme.typography.bodyMedium,
            )
            OutlinedTextField(
                server, { server = it.trim() },
                label = { Text("Server") },
                singleLine = true,
                enabled = !busy,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri),
                modifier = Modifier.fillMaxWidth(),
            )
            OutlinedTextField(
                code, { code = it.trim() },
                label = { Text("Pairing code") },
                singleLine = true,
                enabled = !busy,
                keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Characters),
                modifier = Modifier.fillMaxWidth(),
            )
            error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Button(
                    enabled = !busy && server.isNotEmpty() && code.isNotEmpty(),
                    onClick = {
                        error = null
                        scope.launch {
                            try {
                                if (!CaKey.exists()) status = "Generating an RSA-4096 CA key (this can take a minute)…"
                                val ca = withContext(Dispatchers.Default) { CaKey.getOrCreate() }
                                status = "Pairing…"
                                val push = Notify.pushToken(context)
                                val resp = Api(server, null).pair(code, ca.authorizedKey(), push)
                                prefs.savePairing(server, resp.approver, resp.token)
                                Notify.schedulePolling(context)
                                onPaired()
                            } catch (e: Exception) {
                                error = e.message ?: e.toString()
                            } finally {
                                status = null
                            }
                        }
                    },
                ) { Text("Pair") }
                if (busy) {
                    CircularProgressIndicator(Modifier.size(24.dp))
                    Text(status!!, style = MaterialTheme.typography.bodySmall)
                }
            }
        }
    }
}

package ly.hall.writ.ui

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.rememberNavController
import ly.hall.writ.data.Prefs

@Composable
fun WritNav(openGrant: String?, onOpened: () -> Unit) {
    val context = LocalContext.current
    val prefs = remember { Prefs(context) }
    val nav = rememberNavController()

    LaunchedEffect(openGrant) {
        if (openGrant != null && prefs.paired) {
            nav.navigate("grant/$openGrant") { launchSingleTop = true }
            onOpened()
        }
    }

    NavHost(nav, startDestination = if (prefs.paired) "grants" else "pair") {
        composable("pair") {
            PairScreen(prefs) {
                nav.navigate("grants") { popUpTo("pair") { inclusive = true } }
            }
        }
        composable("grants") {
            GrantsScreen(
                prefs,
                onOpen = { nav.navigate("grant/$it") },
                onUnpaired = { nav.navigate("pair") { popUpTo("grants") { inclusive = true } } },
            )
        }
        composable("grant/{id}") { entry ->
            GrantScreen(
                prefs,
                id = entry.arguments?.getString("id")!!,
                onSession = { nav.navigate("session/$it") },
                onBack = { nav.popBackStack() },
            )
        }
        composable("session/{id}") { entry ->
            SessionScreen(prefs, id = entry.arguments?.getString("id")!!, onBack = { nav.popBackStack() })
        }
    }
}

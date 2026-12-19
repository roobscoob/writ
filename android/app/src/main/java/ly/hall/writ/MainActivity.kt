package ly.hall.writ

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Bundle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.mutableStateOf
import androidx.fragment.app.FragmentActivity
import ly.hall.writ.notify.Notify
import ly.hall.writ.ui.WritNav
import ly.hall.writ.ui.WritTheme

// A FragmentActivity because BiometricPrompt needs one.
class MainActivity : FragmentActivity() {
    private val openGrant = mutableStateOf<String?>(null)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        openGrant.value = intent.getStringExtra(Notify.EXTRA_GRANT)
        if (checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            registerForActivityResult(ActivityResultContracts.RequestPermission()) {}
                .launch(Manifest.permission.POST_NOTIFICATIONS)
        }
        setContent {
            WritTheme {
                WritNav(openGrant = openGrant.value, onOpened = { openGrant.value = null })
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        intent.getStringExtra(Notify.EXTRA_GRANT)?.let { openGrant.value = it }
    }
}

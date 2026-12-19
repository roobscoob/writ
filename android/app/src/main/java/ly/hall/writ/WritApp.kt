package ly.hall.writ

import android.app.Application
import ly.hall.writ.notify.Notify

class WritApp : Application() {
    override fun onCreate() {
        super.onCreate()
        Notify.createChannel(this)
        Notify.schedulePolling(this)
        Notify.registerPushToken(this)
    }
}

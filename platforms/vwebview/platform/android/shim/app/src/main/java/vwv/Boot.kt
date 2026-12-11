package vwv

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/**
 * Включение телефона и обновление самого приложения: фоновое соединение
 * поднимается снова, иначе режим «всегда» жил бы до первой перезагрузки.
 */
class Boot : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        when (intent.action) {
            Intent.ACTION_BOOT_COMPLETED, Intent.ACTION_MY_PACKAGE_REPLACED -> {
                val app = context.applicationContext as? App ?: return
                Socket.apply(app)
            }
        }
    }
}

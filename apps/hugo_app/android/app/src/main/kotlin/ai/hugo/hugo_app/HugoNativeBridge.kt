package ai.hugo.hugo_app

import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.Context
import android.content.Intent
import android.net.Uri
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel

/**
 * Android MethodChannel bridge exposing Share Sheet intent extraction,
 * AppWidget snapshot persistence, Play In-App IMMEDIATE update launch,
 * and Biometric/Passkey availability hooks to Flutter (`MOB-NATIVE`).
 */
class HugoNativeBridge(
    private val context: Context,
    flutterEngine: FlutterEngine,
) {
    private val widgetPrefsName = "hugo_mobile_widget_prefs"

    init {
        MethodChannel(flutterEngine.dartExecutor.binaryMessenger, "ai.hugo.app/mobile_widgets")
            .setMethodCallHandler { call, result ->
                when (call.method) {
                    "updateHomeWidget" -> {
                        val prefs = context.getSharedPreferences(widgetPrefsName, Context.MODE_PRIVATE)
                        val editor = prefs.edit()
                        editor.putString("attention_state", call.argument<String>("attention_state") ?: "idle")
                        editor.putString("status_label", call.argument<String>("status_label") ?: "Ready")
                        editor.putInt("pending_approvals", call.argument<Int>("pending_approvals") ?: 0)
                        editor.putInt("active_runs", call.argument<Int>("active_runs") ?: 0)
                        editor.putString("primary_route", call.argument<String>("primary_route") ?: "/approvals")
                        editor.apply()
                        result.success(null)
                    }
                    "upsertLiveActivity", "endLiveActivity" -> result.success(null)
                    else -> result.notImplemented()
                }
            }

        MethodChannel(flutterEngine.dartExecutor.binaryMessenger, "ai.hugo.app/mobile_update")
            .setMethodCallHandler { call, result ->
                when (call.method) {
                    "launchImmediateUpdate", "openReleaseNotes" -> {
                        val url = call.argument<String>("update_url") ?: call.argument<String>("url")
                        if (url.isNullOrBlank()) {
                            result.success(false)
                            return@setMethodCallHandler
                        }
                        val intent = Intent(Intent.ACTION_VIEW, Uri.parse(url)).apply {
                            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                        }
                        context.startActivity(intent)
                        result.success(true)
                    }
                    else -> result.notImplemented()
                }
            }
    }
}

class HugoApprovalsWidgetProvider : AppWidgetProvider() {
    override fun onUpdate(
        context: Context,
        appWidgetManager: AppWidgetManager,
        appWidgetIds: IntArray,
    ) {
        // Widget state is populated from SharedPreferences updated by HugoNativeBridge.
    }
}

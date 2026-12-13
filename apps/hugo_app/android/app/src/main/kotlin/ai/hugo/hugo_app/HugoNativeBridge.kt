package ai.hugo.hugo_app

import android.app.PendingIntent
import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.ActivityNotFoundException
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.widget.RemoteViews
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel

/**
 * Android MethodChannel bridge exposing Share Sheet intent extraction,
 * AppWidget snapshot persistence + RemoteViews refresh, safe store update
 * intent launch, and Biometric/Passkey hooks to Flutter (`MOB-NATIVE`).
 */
class HugoNativeBridge(
    private val context: Context,
    flutterEngine: FlutterEngine,
) {
    private val shareChannel = MethodChannel(
        flutterEngine.dartExecutor.binaryMessenger,
        "ai.hugo.app/mobile_share",
    )
    private var pendingSharePayload: Map<String, Any?>? = null

    init {
        shareChannel.setMethodCallHandler { call, result ->
            when (call.method) {
                "consumePendingShare" -> {
                    val payload = pendingSharePayload
                    pendingSharePayload = null
                    result.success(payload)
                }
                else -> result.notImplemented()
            }
        }

        MethodChannel(flutterEngine.dartExecutor.binaryMessenger, "ai.hugo.app/mobile_widgets")
            .setMethodCallHandler { call, result ->
                when (call.method) {
                    "updateHomeWidget" -> {
                        val prefs = context.getSharedPreferences(WIDGET_PREFS_NAME, Context.MODE_PRIVATE)
                        val editor = prefs.edit()
                        editor.putString("attention_state", call.argument<String>("attention_state") ?: "idle")
                        editor.putString("status_label", call.argument<String>("status_label") ?: "Ready")
                        editor.putInt("pending_approvals", call.argument<Int>("pending_approvals") ?: 0)
                        editor.putInt("active_runs", call.argument<Int>("active_runs") ?: 0)
                        editor.putString("primary_route", call.argument<String>("primary_route") ?: "/approvals")
                        editor.apply()

                        HugoApprovalsWidgetProvider.refreshAllWidgets(context)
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
                        val rawUrl = call.argument<String>("update_url") ?: call.argument<String>("url")
                        val parsed = parseSafeStoreUri(rawUrl)
                        if (parsed == null) {
                            result.success(false)
                            return@setMethodCallHandler
                        }
                        val intent = Intent(Intent.ACTION_VIEW, parsed).apply {
                            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                        }
                        try {
                            context.startActivity(intent)
                            result.success(true)
                        } catch (_: ActivityNotFoundException) {
                            result.success(false)
                        } catch (_: SecurityException) {
                            result.success(false)
                        }
                    }
                    else -> result.notImplemented()
                }
            }
    }

    /**
     * Extracts ACTION_SEND / ACTION_SEND_MULTIPLE share payloads from an
     * Activity intent and delivers them immediately to Flutter (buffering for
     * cold start consumption via `consumePendingShare`).
     */
    fun handleShareIntent(intent: Intent?) {
        val payload = extractSharePayload(intent) ?: return
        pendingSharePayload = payload
        shareChannel.invokeMethod("onSharePayload", payload, object : MethodChannel.Result {
            override fun success(result: Any?) {
                if (pendingSharePayload === payload) pendingSharePayload = null
            }

            override fun error(errorCode: String, errorMessage: String?, errorDetails: Any?) {}

            override fun notImplemented() {}
        })
    }

    companion object {
        const val WIDGET_PREFS_NAME = "hugo_mobile_widget_prefs"

        fun parseSafeStoreUri(rawUrl: String?): Uri? {
            if (rawUrl.isNullOrBlank()) return null
            val uri = Uri.parse(rawUrl.trim())
            val scheme = uri.scheme?.lowercase() ?: return null
            return when (scheme) {
                "https" -> if (!uri.host.isNullOrBlank()) uri else null
                "market" -> uri
                else -> null
            }
        }

        fun extractSharePayload(intent: Intent?): Map<String, Any?>? {
            if (intent == null) return null
            val action = intent.action ?: return null
            if (action != Intent.ACTION_SEND && action != Intent.ACTION_SEND_MULTIPLE) {
                return null
            }

            val mimeType = intent.type ?: "*/*"
            val text = intent.getStringExtra(Intent.EXTRA_TEXT)?.trim().orEmpty()
            val subject = intent.getStringExtra(Intent.EXTRA_SUBJECT)?.trim().orEmpty()
            val attachments = mutableListOf<Map<String, Any?>>()

            if (action == Intent.ACTION_SEND) {
                val streamUri = readStreamUri(intent)
                if (streamUri != null) {
                    attachments.add(
                        mapOf(
                            "name" to (streamUri.lastPathSegment ?: "shared_file"),
                            "uri" to streamUri.toString(),
                            "mime_type" to mimeType,
                        ),
                    )
                }
            } else if (action == Intent.ACTION_SEND_MULTIPLE) {
                for (streamUri in readStreamUris(intent)) {
                    attachments.add(
                        mapOf(
                            "name" to (streamUri.lastPathSegment ?: "shared_file"),
                            "uri" to streamUri.toString(),
                            "mime_type" to mimeType,
                        ),
                    )
                }
            }

            if (text.isEmpty() && subject.isEmpty() && attachments.isEmpty()) {
                return null
            }

            val extractedUrl = if (
                (text.startsWith("https://") || text.startsWith("http://")) &&
                !text.any { it.isWhitespace() }
            ) {
                text
            } else {
                ""
            }
            val extractedText = if (extractedUrl.isNotEmpty()) subject else text.ifEmpty { subject }

            return mapOf(
                "text" to extractedText,
                "url" to extractedUrl,
                "attachments" to attachments,
            )
        }

        @Suppress("DEPRECATION")
        private fun readStreamUri(intent: Intent): Uri? {
            return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                intent.getParcelableExtra(Intent.EXTRA_STREAM, Uri::class.java)
            } else {
                intent.getParcelableExtra(Intent.EXTRA_STREAM)
            }
        }

        @Suppress("DEPRECATION")
        private fun readStreamUris(intent: Intent): List<Uri> {
            return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                intent.getParcelableArrayListExtra(Intent.EXTRA_STREAM, Uri::class.java) ?: emptyList()
            } else {
                intent.getParcelableArrayListExtra<Uri>(Intent.EXTRA_STREAM) ?: emptyList()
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
        for (appWidgetId in appWidgetIds) {
            updateSingleWidget(context, appWidgetManager, appWidgetId)
        }
    }

    companion object {
        fun refreshAllWidgets(context: Context) {
            val manager = AppWidgetManager.getInstance(context)
            val component = ComponentName(context, HugoApprovalsWidgetProvider::class.java)
            val ids = manager.getAppWidgetIds(component)
            for (id in ids) {
                updateSingleWidget(context, manager, id)
            }
        }

        private fun updateSingleWidget(
            context: Context,
            appWidgetManager: AppWidgetManager,
            appWidgetId: Int,
        ) {
            val prefs = context.getSharedPreferences(
                HugoNativeBridge.WIDGET_PREFS_NAME,
                Context.MODE_PRIVATE,
            )
            val statusLabel = prefs.getString("status_label", "Ready") ?: "Ready"
            val pendingApprovals = prefs.getInt("pending_approvals", 0)
            val activeRuns = prefs.getInt("active_runs", 0)
            val primaryRoute = prefs.getString("primary_route", "/approvals") ?: "/approvals"

            val views = RemoteViews(context.packageName, R.layout.hugo_approvals_widget)
            views.setTextViewText(R.id.hugo_widget_status, statusLabel)
            views.setTextViewText(
                R.id.hugo_widget_counts,
                "Approvals: $pendingApprovals • Active: $activeRuns",
            )

            val deepLinkPath = if (primaryRoute.startsWith("/")) primaryRoute else "/$primaryRoute"
            val launchIntent = Intent(
                Intent.ACTION_VIEW,
                Uri.parse("hugo:/$deepLinkPath"),
                context,
                MainActivity::class.java,
            ).apply {
                flags = Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP
            }
            val pendingFlags = PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            val pendingIntent = PendingIntent.getActivity(context, appWidgetId, launchIntent, pendingFlags)
            views.setOnClickPendingIntent(R.id.hugo_widget_root, pendingIntent)

            appWidgetManager.updateAppWidget(appWidgetId, views)
        }
    }
}

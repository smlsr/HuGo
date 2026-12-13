package ai.hugo.hugo_app

import android.content.Intent
import android.os.Bundle
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine

class MainActivity : FlutterActivity() {
    private var nativeBridge: HugoNativeBridge? = null
    private var deferredShareIntent: Intent? = null
    private var restoredFromState = false

    override fun onCreate(savedInstanceState: Bundle?) {
        restoredFromState = savedInstanceState != null
        super.onCreate(savedInstanceState)
    }

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        val bridge = HugoNativeBridge(this, flutterEngine).also { nativeBridge = it }
        val pending = deferredShareIntent ?: intent
        deferredShareIntent = null
        val fromHistory = (pending?.flags ?: 0) and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY != 0
        if (!fromHistory && !restoredFromState) {
            bridge.handleShareIntent(pending)
        }
        consumeShareIntent(pending)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        nativeBridge?.handleShareIntent(intent) ?: run { deferredShareIntent = intent }
        consumeShareIntent(intent)
    }

    private fun consumeShareIntent(i: Intent?) {
        if (i?.action == Intent.ACTION_SEND || i?.action == Intent.ACTION_SEND_MULTIPLE) {
            setIntent(Intent(Intent.ACTION_MAIN))
        }
    }
}

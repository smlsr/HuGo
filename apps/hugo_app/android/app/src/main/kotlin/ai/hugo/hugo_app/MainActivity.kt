package ai.hugo.hugo_app

import android.content.Intent
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine

class MainActivity : FlutterActivity() {
    private var nativeBridge: HugoNativeBridge? = null
    private var deferredShareIntent: Intent? = null

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        val bridge = HugoNativeBridge(this, flutterEngine)
        nativeBridge = bridge
        val pending = deferredShareIntent ?: intent
        deferredShareIntent = null
        bridge.handleShareIntent(pending)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        if (nativeBridge != null) {
            nativeBridge?.handleShareIntent(intent)
        } else {
            deferredShareIntent = intent
        }
    }
}

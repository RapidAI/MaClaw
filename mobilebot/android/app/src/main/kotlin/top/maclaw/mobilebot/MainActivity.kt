package top.maclaw.mobilebot

import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.Signature
import android.os.Build
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.EventChannel
import io.flutter.plugin.common.MethodChannel
import java.security.MessageDigest

class MainActivity : FlutterActivity() {
    /**
     * A link from outside the app that nobody has taken yet.
     *
     * The Dart side asks for the launch link once and listens for the ones
     * that arrive later. A link that shows up in between (the engine starts
     * a moment after the intent arrives) has nobody to tell, so it waits
     * here until one of the two paths picks it up.
     */
    private var pendingLink: String? = null

    /** Where the links that arrive while the app runs go. */
    private var linkSink: EventChannel.EventSink? = null

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        // The intent the activity was started with is the first link. It is
        // read here, once: onNewIntent replaces the intent, so reading it
        // later would hand out the wrong link.
        if (pendingLink == null) {
            pendingLink = intent?.dataString
        }
        MethodChannel(
            flutterEngine.dartExecutor.binaryMessenger,
            "maclawgo/deeplink",
        ).setMethodCallHandler { call, result ->
            when (call.method) {
                "getInitialLink" -> {
                    val link = pendingLink
                    pendingLink = null
                    result.success(link)
                }
                else -> result.notImplemented()
            }
        }
        EventChannel(
            flutterEngine.dartExecutor.binaryMessenger,
            "maclawgo/deeplink/events",
        ).setStreamHandler(object : EventChannel.StreamHandler {
            override fun onListen(arguments: Any?, events: EventChannel.EventSink?) {
                linkSink = events
                // A link that arrived before anybody listened is still
                // waiting: hand it over now.
                val link = pendingLink
                if (link != null) {
                    pendingLink = null
                    events?.success(link)
                }
            }

            override fun onCancel(arguments: Any?) {
                linkSink = null
            }
        })
        MethodChannel(
            flutterEngine.dartExecutor.binaryMessenger,
            "maclawgo/update",
        ).setMethodCallHandler { call, result ->
            when (call.method) {
                "apkSignatureMatches" -> {
                    val path = call.argument<String>("path")
                    // null = could not determine (unreadable archive, no
                    // signer certs) — the Dart side then lets the installer
                    // proceed and report its own error.
                    result.success(path?.let { apkSignatureMatches(it) })
                }
                else -> result.notImplemented()
            }
        }
    }

    /**
     * A link that arrives while the app is running.
     *
     * The activity is singleTop, so a second link comes in here instead of
     * starting a second activity.
     */
    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        val data = intent.dataString ?: return
        val sink = linkSink
        if (sink != null) {
            sink.success(data)
        } else {
            // Nobody is listening yet: it waits for the Dart side.
            pendingLink = data
        }
    }

    /**
     * Compares the downloaded APK's signing certificate against the installed
     * app's own. `false` is a REAL mismatch (the OS would fail the install
     * with INSTALL_FAILED_UPDATE_INCOMPATIBLE); `null` means undeterminable:
     * the archive could not be parsed, holds a different applicationId, or
     * its signer set is empty. The empty case matters — `getPackageArchiveInfo`
     * returns no `signingInfo` on Android 9/10, and a v2-only APK exposes no
     * legacy `signatures` below API 28, so treating the empty set as a
     * mismatch would block every legitimate same-key update on those devices
     * with the "签名不一致" error.
     */
    private fun apkSignatureMatches(apkPath: String): Boolean? {
        return try {
            val pm = packageManager
            val flag = signingFlags()
            val apkInfo = pm.getPackageArchiveInfo(apkPath, flag) ?: return null
            // A different applicationId installs as a separate app — no
            // update conflict either way; leave the decision to the installer.
            if (apkInfo.packageName != packageName) return null
            val apkCerts = certHashes(apkInfo)
            val myCerts = certHashes(pm.getPackageInfo(packageName, flag))
            if (apkCerts.isEmpty() || myCerts.isEmpty()) return null
            apkCerts == myCerts
        } catch (e: Exception) {
            null
        }
    }

    /**
     * GET_SIGNING_CERTIFICATES fills `signingInfo` (installed apps, and
     * archives on API 30+); GET_SIGNATURES keeps the legacy `signatures`
     * list readable, which is the only source that works on Android 9/10
     * archives and pre-P devices — request both and prefer signingInfo.
     */
    private fun signingFlags(): Int =
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            PackageManager.GET_SIGNING_CERTIFICATES or
                @Suppress("DEPRECATION") PackageManager.GET_SIGNATURES
        } else {
            @Suppress("DEPRECATION")
            PackageManager.GET_SIGNATURES
        }

    private fun certHashes(info: android.content.pm.PackageInfo): Set<String> {
        val signers: Array<Signature> =
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                val viaSigningInfo = info.signingInfo?.apkContentsSigners
                if (!viaSigningInfo.isNullOrEmpty()) {
                    viaSigningInfo
                } else {
                    @Suppress("DEPRECATION")
                    info.signatures ?: emptyArray()
                }
            } else {
                @Suppress("DEPRECATION")
                info.signatures ?: emptyArray()
            }
        val md = MessageDigest.getInstance("SHA-256")
        return signers
            .map { md.digest(it.toByteArray()).joinToString("") { b -> "%02x".format(b) } }
            .toSet()
    }
}

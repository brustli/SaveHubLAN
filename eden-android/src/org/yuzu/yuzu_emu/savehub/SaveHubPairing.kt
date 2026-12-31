// SPDX-FileCopyrightText: Copyright 2026 SaveHub LAN Contributors
// SPDX-License-Identifier: GPL-3.0-or-later

package org.yuzu.yuzu_emu.savehub

import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.util.Base64
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.lifecycle.lifecycleScope
import com.google.android.material.dialog.MaterialAlertDialogBuilder
import com.journeyapps.barcodescanner.ScanOptions
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.lang.ref.WeakReference

data class PairingConfig(
    val lanUrl: String,
    val remoteUrl: String = "",
    val authToken: String = "",
    val serverName: String = ""
)

/**
 * Handles offline QR scanning (zxing-android-embedded), savehub://pair deep links,
 * SHP1 compact pairing strings, and 6-digit code claim integration.
 */
object SaveHubPairing {
    private var boundActivityRef: WeakReference<Activity>? = null
    private var scannerLauncher: ((ScanOptions) -> Unit)? = null
    private var pendingScanCallback: ((String) -> Unit)? = null

    fun bindScanner(activity: Activity, launcher: (ScanOptions) -> Unit) {
        boundActivityRef = WeakReference(activity)
        scannerLauncher = launcher
    }

    fun startQrScan(activity: Activity, onScanned: (String) -> Unit): Boolean {
        val hasCamera = activity.packageManager.hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY)
        if (!hasCamera) {
            Toast.makeText(
                activity,
                "当前设备未检测到摄像头，请点「6 位配对码 / 粘贴」完成配置",
                Toast.LENGTH_LONG
            ).show()
            return false
        }
        val launcher = scannerLauncher
        val bound = boundActivityRef?.get()
        if (launcher == null || bound == null || bound.isFinishing) {
            Toast.makeText(
                activity,
                "扫码组件未就绪，请返回主页后重试或使用「6 位配对码 / 粘贴」",
                Toast.LENGTH_LONG
            ).show()
            return false
        }
        pendingScanCallback = onScanned
        val options = ScanOptions().apply {
            setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            setPrompt("请对准 PC / NAS 网页中的 SaveHub 配对二维码")
            setBeepEnabled(true)
            setBarcodeImageEnabled(false)
            setOrientationLocked(false)
        }
        launcher.invoke(options)
        return true
    }

    fun onQrScanResult(contents: String?) {
        val cb = pendingScanCallback
        pendingScanCallback = null
        val raw = contents?.trim().orEmpty()
        if (raw.isNotEmpty() && cb != null) {
            cb.invoke(raw)
        }
    }

    /**
     * Parses any SaveHub pairing payload offline:
     * 1) savehub://pair?lan=...&remote=...&token=...&name=...
     * 2) SHP1.<base64url(json)>
     * 3) Plain http(s)://host:port (optionally with ?token=...) from PWA QR tab
     */
    fun parsePairingText(rawInput: String): PairingConfig? {
        val text = rawInput.trim()
        if (text.isEmpty()) return null

        // Format 1: savehub://pair?...
        if (text.startsWith("savehub://", ignoreCase = true)) {
            return parseDeepLinkUri(Uri.parse(text))
        }

        // Format 2: SHP1.<base64url(json)>
        if (text.startsWith("SHP1.", ignoreCase = true)) {
            val encoded = text.substring(5).trim()
            return runCatching {
                val decoded = Base64.decode(
                    encoded,
                    Base64.URL_SAFE or Base64.NO_WRAP or Base64.NO_PADDING
                )
                val obj = JSONObject(String(decoded, Charsets.UTF_8))
                val lan = normalizeUrl(obj.optString("lan", ""))
                val remote = normalizeUrl(obj.optString("remote", ""))
                val token = obj.optString("token", "").trim()
                val name = obj.optString("name", "").trim()
                if (lan.isEmpty() && remote.isEmpty()) null
                else PairingConfig(lanUrl = lan, remoteUrl = remote, authToken = token, serverName = name)
            }.getOrNull()
        }

        // Format 3: Plain HTTP/HTTPS URL (graceful fallback if user scanned the PWA browser QR)
        if (text.startsWith("http://", ignoreCase = true) ||
            text.startsWith("https://", ignoreCase = true)
        ) {
            return runCatching {
                val uri = Uri.parse(text)
                val scheme = uri.scheme ?: return null
                val host = uri.host ?: return null
                val portPart = if (uri.port > 0) ":${uri.port}" else ""
                val baseUrl = "$scheme://$host$portPart"
                val token = uri.getQueryParameter("token")?.trim().orEmpty()
                PairingConfig(lanUrl = baseUrl, authToken = token)
            }.getOrNull()
        }

        return null
    }

    private fun parseDeepLinkUri(uri: Uri?): PairingConfig? {
        if (uri == null) return null
        if (!uri.scheme.equals("savehub", ignoreCase = true)) return null
        val lan = normalizeUrl(uri.getQueryParameter("lan").orEmpty())
        val remote = normalizeUrl(uri.getQueryParameter("remote").orEmpty())
        val token = uri.getQueryParameter("token")?.trim().orEmpty()
        val name = uri.getQueryParameter("name")?.trim().orEmpty()
        if (lan.isEmpty() && remote.isEmpty()) return null
        return PairingConfig(lanUrl = lan, remoteUrl = remote, authToken = token, serverName = name)
    }

    fun applyConfigToPrefs(cfg: PairingConfig) {
        SaveHubPrefs.enabled = true
        if (cfg.lanUrl.isNotBlank()) {
            SaveHubPrefs.serverUrl = cfg.lanUrl
        }
        SaveHubPrefs.fallbackServerUrl = cfg.remoteUrl
        SaveHubPrefs.authToken = cfg.authToken
        SaveHubPrefs.refreshStatusSummary()
    }

    /**
     * Handles system-camera or browser-triggered savehub://pair?... deep links on MainActivity
     * with an explicit confirmation prompt before overwriting local settings.
     */
    fun handlePairingIntent(activity: ComponentActivity, intent: Intent?) {
        if (intent == null || intent.action != Intent.ACTION_VIEW) return
        val data = intent.data ?: return
        if (!data.scheme.equals("savehub", ignoreCase = true) ||
            !data.host.equals("pair", ignoreCase = true)
        ) {
            return
        }
        // Clear URI so orientation changes never re-show the prompt.
        intent.data = null

        val cfg = parseDeepLinkUri(data)
        if (cfg == null) {
            Toast.makeText(activity, "无效的 SaveHub 配对链接", Toast.LENGTH_SHORT).show()
            return
        }

        val summary = buildString {
            if (cfg.lanUrl.isNotBlank()) append("局域网主地址：${cfg.lanUrl}\n")
            if (cfg.remoteUrl.isNotBlank()) append("外网备用地址：${cfg.remoteUrl}\n")
            append(
                if (cfg.authToken.isNotBlank()) "访问令牌：已自动包含（🔒 保护已开启）"
                else "访问令牌：未启用（局域网免密）"
            )
        }

        MaterialAlertDialogBuilder(activity)
            .setTitle("发现 SaveHub LAN 配对配置")
            .setMessage("是否立即应用以下云存档服务端配置并测试连接？\n\n$summary")
            .setPositiveButton("立即应用") { _, _ ->
                applyConfigToPrefs(cfg)
                Toast.makeText(activity, "已应用 SaveHub 配对配置，正在测试连接...", Toast.LENGTH_SHORT).show()
                activity.lifecycleScope.launch {
                    val res = withContext(Dispatchers.IO) {
                        runCatching {
                            SaveHubClient.healthCheckAny(SaveHubPrefs.configuredUrls(), SaveHubPrefs.authToken)
                        }
                    }
                    res.onSuccess { h ->
                        val via = h.activeUrl.removePrefix("http://").removePrefix("https://")
                        Toast.makeText(
                            activity,
                            "✅ 配对成功 [$via] · 云端 ${h.gameCount} 款游戏",
                            Toast.LENGTH_LONG
                        ).show()
                        SaveHubSyncManager.syncOnAppForegroundAsync()
                    }.onFailure { err ->
                        Toast.makeText(
                            activity,
                            "已保存配置，但测试连接暂未通过：${err.message}",
                            Toast.LENGTH_LONG
                        ).show()
                    }
                }
            }
            .setNegativeButton("取消", null)
            .show()
    }

    fun normalizeUrl(raw: String): String {
        val trimmed = raw.trim().trimEnd('/')
        if (trimmed.isEmpty()) return ""
        return if (trimmed.startsWith("http://", ignoreCase = true) ||
            trimmed.startsWith("https://", ignoreCase = true)
        ) {
            trimmed
        } else {
            "http://$trimmed"
        }
    }
}

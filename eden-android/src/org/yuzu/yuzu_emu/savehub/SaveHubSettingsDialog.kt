// SPDX-FileCopyrightText: Copyright 2026 SaveHub LAN Contributors
// SPDX-License-Identifier: GPL-3.0-or-later

package org.yuzu.yuzu_emu.savehub

import android.content.ClipboardManager
import android.content.Context
import android.content.res.Configuration
import android.text.InputType
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import androidx.fragment.app.Fragment
import androidx.lifecycle.lifecycleScope
import com.google.android.material.button.MaterialButton
import com.google.android.material.dialog.MaterialAlertDialogBuilder
import com.google.android.material.materialswitch.MaterialSwitch
import com.google.android.material.textfield.TextInputEditText
import com.google.android.material.textfield.TextInputLayout
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * Pure-Kotlin Material 3 settings dialog for SaveHub LAN inside Eden's HomeSettings screen.
 * Supports primary (LAN) + fallback (Tailscale) dual-URL automatic parallel probing,
 * and adapts to landscape phones with a compact 2-column layout.
 */
object SaveHubSettingsDialog {
    fun show(fragment: Fragment) {
        val ctx = fragment.requireContext()
        val density = ctx.resources.displayMetrics.density
        val isLandscape =
            ctx.resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE

        val hPad = ((if (isLandscape) 16 else 20) * density).toInt()
        val vPad = ((if (isLandscape) 4 else 10) * density).toInt()
        val gap = ((if (isLandscape) 4 else 10) * density).toInt()
        val colGap = (10 * density).toInt()

        val container = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(hPad, vPad, hPad, vPad)
        }

        // Top quick-pairing row: offline QR scanner + 6-digit pairing code / clipboard paste
        val pairRow = LinearLayout(ctx).apply {
            orientation = LinearLayout.HORIZONTAL
            setPadding(0, 0, 0, gap)
        }
        val btnScanQr = MaterialButton(ctx).apply {
            text = if (isLandscape) "📷 扫码一键配对" else "📷 扫码配对"
            textSize = if (isLandscape) 12.5f else 13.5f
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginEnd = (8 * density).toInt()
            }
        }
        val btnCodePair = MaterialButton(ctx).apply {
            text = if (isLandscape) "🔑 6位码 / 粘贴配对" else "🔑 配对码 / 粘贴"
            textSize = if (isLandscape) 12.5f else 13.5f
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f)
        }
        pairRow.addView(btnScanQr)
        pairRow.addView(btnCodePair)
        container.addView(pairRow)

        val switchEnabled = MaterialSwitch(ctx).apply {
            text = if (isLandscape) "进出游戏自动同步" else "启用进游戏前自动拉取 & 退出后自动上传"
            isChecked = SaveHubPrefs.enabled
            textSize = if (isLandscape) 13f else 14f
        }
        val switchAutoStart = MaterialSwitch(ctx).apply {
            text = if (isLandscape) "打开首页自动补传" else "打开 App 首页自动静默同步（含离线补传）"
            isChecked = SaveHubPrefs.autoSyncOnAppStart
            textSize = if (isLandscape) 13f else 14f
        }

        if (isLandscape) {
            val switchRow = LinearLayout(ctx).apply {
                orientation = LinearLayout.HORIZONTAL
            }
            switchEnabled.layoutParams =
                LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                    marginEnd = colGap
                }
            switchAutoStart.layoutParams =
                LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f)
            switchRow.addView(switchEnabled)
            switchRow.addView(switchAutoStart)
            container.addView(switchRow)
        } else {
            container.addView(switchEnabled)
            container.addView(switchAutoStart)
        }

        val urlInput = TextInputEditText(ctx).apply {
            setText(SaveHubPrefs.serverUrl)
            isSingleLine = true
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI
            if (isLandscape) textSize = 13f
        }
        val urlLayout = TextInputLayout(ctx).apply {
            hint = if (isLandscape) "主地址 (局域网 IP)" else "主地址 (家里局域网，例: http://192.168.0.101:8765)"
            setPadding(0, gap, 0, 0)
            addView(urlInput)
        }

        val fallbackUrlInput = TextInputEditText(ctx).apply {
            setText(SaveHubPrefs.fallbackServerUrl)
            isSingleLine = true
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI
            if (isLandscape) textSize = 13f
        }
        val fallbackUrlLayout = TextInputLayout(ctx).apply {
            hint = if (isLandscape) "备用地址 (Tailscale，可选)" else "备用地址 (外网 Tailscale，例: http://100.x.y.z:8765)"
            setPadding(0, gap, 0, 0)
            addView(fallbackUrlInput)
        }

        if (isLandscape) {
            val urlRow = LinearLayout(ctx).apply {
                orientation = LinearLayout.HORIZONTAL
            }
            urlLayout.layoutParams =
                LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                    marginEnd = colGap
                }
            fallbackUrlLayout.layoutParams =
                LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f)
            urlRow.addView(urlLayout)
            urlRow.addView(fallbackUrlLayout)
            container.addView(urlRow)
        } else {
            container.addView(urlLayout)
            container.addView(fallbackUrlLayout)
        }

        val tokenInput = TextInputEditText(ctx).apply {
            setText(SaveHubPrefs.authToken)
            isSingleLine = true
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
            if (isLandscape) textSize = 13f
        }
        val tokenLayout = TextInputLayout(ctx).apply {
            hint = "访问令牌 auth_token (免密留空)"
            endIconMode = TextInputLayout.END_ICON_PASSWORD_TOGGLE
            setPadding(0, gap, 0, 0)
            addView(tokenInput)
        }

        val deviceInput = TextInputEditText(ctx).apply {
            setText(SaveHubPrefs.deviceName)
            isSingleLine = true
            inputType = InputType.TYPE_CLASS_TEXT
            if (isLandscape) textSize = 13f
        }
        val deviceLayout = TextInputLayout(ctx).apply {
            hint = "设备标识 (默认 android)"
            setPadding(0, gap, 0, 0)
            addView(deviceInput)
        }

        if (isLandscape) {
            val fieldRow = LinearLayout(ctx).apply {
                orientation = LinearLayout.HORIZONTAL
            }
            tokenLayout.layoutParams =
                LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1.3f).apply {
                    marginEnd = colGap
                }
            deviceLayout.layoutParams =
                LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 0.7f)
            fieldRow.addView(tokenLayout)
            fieldRow.addView(deviceLayout)
            container.addView(fieldRow)
        } else {
            container.addView(tokenLayout)
            container.addView(deviceLayout)
        }

        val statusText = TextView(ctx).apply {
            text = "双地址并发自动探测：在家免开 Tailscale 直连局域网，在外开 Tailscale 自动走外网通道。"
            setPadding(0, gap, 0, gap)
            textSize = if (isLandscape) 12f else 13f
        }
        container.addView(statusText)

        val btnRow = LinearLayout(ctx).apply {
            orientation = LinearLayout.HORIZONTAL
        }
        val btnTest = MaterialButton(ctx).apply {
            text = "测试连接"
            layoutParams =
                LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                    marginEnd = (8 * density).toInt()
                }
        }
        val btnSyncAll = MaterialButton(ctx).apply {
            text = "立即全量同步"
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f)
        }
        btnRow.addView(btnTest)
        btnRow.addView(btnSyncAll)
        container.addView(btnRow)

        fun applyInputs() {
            SaveHubPrefs.enabled = switchEnabled.isChecked
            SaveHubPrefs.autoSyncOnAppStart = switchAutoStart.isChecked
            SaveHubPrefs.serverUrl = urlInput.text?.toString().orEmpty()
            SaveHubPrefs.fallbackServerUrl = fallbackUrlInput.text?.toString().orEmpty()
            SaveHubPrefs.authToken = tokenInput.text?.toString().orEmpty()
            SaveHubPrefs.deviceName = deviceInput.text?.toString().orEmpty()
        }

        fun applyPairedConfig(cfg: PairingConfig, sourceLabel: String) {
            SaveHubPairing.applyConfigToPrefs(cfg)
            if (fragment.isAdded) {
                switchEnabled.isChecked = true
                if (cfg.lanUrl.isNotBlank()) urlInput.setText(cfg.lanUrl)
                fallbackUrlInput.setText(cfg.remoteUrl)
                tokenInput.setText(cfg.authToken)
                statusText.text = "✅ ${sourceLabel}成功，正在自动测试连接..."
                btnTest.performClick()
            } else {
                Toast.makeText(ctx, "✅ ${sourceLabel}成功，已自动保存配置", Toast.LENGTH_LONG).show()
            }
        }

        btnScanQr.setOnClickListener {
            val act = fragment.activity
            if (act == null) {
                Toast.makeText(ctx, "当前页面不可用，请重试", Toast.LENGTH_SHORT).show()
                return@setOnClickListener
            }
            SaveHubPairing.startQrScan(act) { raw ->
                val parsed = SaveHubPairing.parsePairingText(raw)
                if (parsed == null) {
                    if (fragment.isAdded) {
                        statusText.text = "❌ 无法识别该二维码内容，请扫描 PC / NAS 网页中的 SaveHub 配对二维码"
                    }
                    Toast.makeText(ctx, "无法识别该二维码内容", Toast.LENGTH_LONG).show()
                } else {
                    applyPairedConfig(parsed, "扫码配对")
                }
            }
        }

        btnCodePair.setOnClickListener {
            val miniPad = (16 * density).toInt()
            val miniBox = LinearLayout(ctx).apply {
                orientation = LinearLayout.VERTICAL
                setPadding(miniPad, (8 * density).toInt(), miniPad, (4 * density).toInt())
            }
            val codeInput = TextInputEditText(ctx).apply {
                isSingleLine = true
                inputType = InputType.TYPE_CLASS_TEXT
            }
            val codeLayout = TextInputLayout(ctx).apply {
                hint = "6 位数字配对码，或粘贴 SHP1 / savehub://pair 串"
                addView(codeInput)
            }
            val hostInput = TextInputEditText(ctx).apply {
                val cur = urlInput.text?.toString().orEmpty().trim()
                setText(cur.ifBlank { SaveHubPrefs.serverUrl })
                isSingleLine = true
                inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI
            }
            val hostLayout = TextInputLayout(ctx).apply {
                hint = "服务端地址（仅输入 6 位数字配对码时需要）"
                setPadding(0, (8 * density).toInt(), 0, 0)
                addView(hostInput)
            }
            val btnPaste = MaterialButton(ctx).apply {
                text = "📋 从剪贴板粘贴配对串"
                setOnClickListener {
                    val cm = ctx.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
                    val clip = cm?.primaryClip?.getItemAt(0)?.coerceToText(ctx)?.toString()?.trim().orEmpty()
                    if (clip.isBlank()) {
                        Toast.makeText(ctx, "剪贴板为空", Toast.LENGTH_SHORT).show()
                    } else {
                        codeInput.setText(clip)
                    }
                }
            }
            miniBox.addView(codeLayout)
            miniBox.addView(hostLayout)
            miniBox.addView(btnPaste)

            MaterialAlertDialogBuilder(ctx)
                .setTitle("6 位配对码 / 粘贴配对串")
                .setView(miniBox)
                .setPositiveButton("确认配对") { _, _ ->
                    val raw = codeInput.text?.toString()?.trim().orEmpty()
                    if (raw.isEmpty()) {
                        Toast.makeText(ctx, "请输入 6 位配对码或粘贴配对串", Toast.LENGTH_SHORT).show()
                        return@setPositiveButton
                    }
                    // 1. Offline parse for savehub://pair, SHP1., or http(s):// URLs
                    val offline = SaveHubPairing.parsePairingText(raw)
                    if (offline != null) {
                        applyPairedConfig(offline, "配对串导入")
                        return@setPositiveButton
                    }
                    // 2. Online 6-digit pairing code exchange (unauthenticated POST /api/pairing/claim)
                    val digits = raw.filter { it.isDigit() }
                    if (digits.length != 6) {
                        statusText.text = "❌ 输入格式无法识别：请输入 6 位数字配对码，或粘贴 SHP1 / savehub://pair 配对串"
                        return@setPositiveButton
                    }
                    val candidates = listOfNotNull(
                        hostInput.text?.toString()?.trim()?.takeIf { it.isNotBlank() },
                        urlInput.text?.toString()?.trim()?.takeIf { it.isNotBlank() },
                        fallbackUrlInput.text?.toString()?.trim()?.takeIf { it.isNotBlank() }
                    ).distinct()
                    btnCodePair.isEnabled = false
                    statusText.text = "正在通过 6 位配对码拉取服务端配置..."
                    fragment.viewLifecycleOwner.lifecycleScope.launch {
                        val res = withContext(Dispatchers.IO) {
                            runCatching { SaveHubClient.claimPairingCode(candidates, digits) }
                        }
                        btnCodePair.isEnabled = true
                        res.onSuccess { cfg ->
                            applyPairedConfig(cfg, "6 位配对码")
                        }.onFailure { err ->
                            statusText.text = "❌ 配对失败：${err.message}"
                        }
                    }
                }
                .setNegativeButton("取消", null)
                .show()
        }

        btnTest.setOnClickListener {
            applyInputs()
            val urls = SaveHubPrefs.configuredUrls()
            btnTest.isEnabled = false
            statusText.text = "正在探测 ${urls.joinToString(" / ")} ..."
            fragment.viewLifecycleOwner.lifecycleScope.launch {
                val res = withContext(Dispatchers.IO) {
                    runCatching {
                        SaveHubClient.healthCheckAny(urls, SaveHubPrefs.authToken)
                    }
                }
                btnTest.isEnabled = true
                res.onSuccess { h ->
                    val deckStr = if (h.deckOnline) "Steam Deck 在线" else "Steam Deck 未在线"
                    val via = h.activeUrl.removePrefix("http://").removePrefix("https://")
                    statusText.text =
                        "✅ 连接成功 [$via] (v${h.version}) · 云端 ${h.gameCount} 款游戏 · 冲突 ${h.conflictCount} 个 · $deckStr"
                }.onFailure { err ->
                    statusText.text = "❌ 连接失败：${err.message}（请检查网络、Token 与 PC 服务端）"
                }
            }
        }

        btnSyncAll.setOnClickListener {
            applyInputs()
            btnSyncAll.isEnabled = false
            statusText.text = "正在自动择优线路并执行全量双向对账..."
            fragment.viewLifecycleOwner.lifecycleScope.launch {
                val res = withContext(Dispatchers.IO) {
                    runCatching { SaveHubSyncManager.syncAllNow() }
                }
                btnSyncAll.isEnabled = true
                res.onSuccess { s ->
                    statusText.text =
                        "✅ 同步完成：拉取 ${s.pulled} 个，上传 ${s.pushed} 个，冲突 ${s.conflicts} 个"
                }.onFailure { err ->
                    statusText.text = "❌ 同步失败：${err.message}"
                }
            }
        }

        val scroll = ScrollView(ctx).apply { addView(container) }

        MaterialAlertDialogBuilder(ctx)
            .setTitle("SaveHub LAN 云存档")
            .setView(scroll)
            .setPositiveButton("保存") { _, _ ->
                applyInputs()
                Toast.makeText(ctx, "SaveHub LAN 设置已保存", Toast.LENGTH_SHORT).show()
            }
            .setNegativeButton("取消", null)
            .show()
    }
}

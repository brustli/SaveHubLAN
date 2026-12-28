// SPDX-FileCopyrightText: Copyright 2026 SaveHub LAN Contributors
// SPDX-License-Identifier: GPL-3.0-or-later

package org.yuzu.yuzu_emu.savehub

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
 * Adapts to landscape phones with a compact 2-column layout so fields and action buttons fit cleanly.
 */
object SaveHubSettingsDialog {
    fun show(fragment: Fragment) {
        val ctx = fragment.requireContext()
        val density = ctx.resources.displayMetrics.density
        val isLandscape =
            ctx.resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE

        val hPad = ((if (isLandscape) 16 else 20) * density).toInt()
        val vPad = ((if (isLandscape) 6 else 10) * density).toInt()
        val gap = ((if (isLandscape) 6 else 10) * density).toInt()
        val colGap = (10 * density).toInt()

        val container = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(hPad, vPad, hPad, vPad)
        }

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
            if (isLandscape) textSize = 14f
        }
        val urlLayout = TextInputLayout(ctx).apply {
            hint = "PC 服务端地址 (局域网或 Tailscale IP，例: http://192.168.0.101:8765)"
            setPadding(0, gap, 0, 0)
            addView(urlInput)
        }
        container.addView(urlLayout)

        val tokenInput = TextInputEditText(ctx).apply {
            setText(SaveHubPrefs.authToken)
            isSingleLine = true
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
            if (isLandscape) textSize = 14f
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
            if (isLandscape) textSize = 14f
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
            text = "离线游玩 0 阻塞；回家连上 Wi-Fi 或开启 Tailscale 后打开首页即自动同步。"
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
            SaveHubPrefs.authToken = tokenInput.text?.toString().orEmpty()
            SaveHubPrefs.deviceName = deviceInput.text?.toString().orEmpty()
        }

        btnTest.setOnClickListener {
            applyInputs()
            btnTest.isEnabled = false
            statusText.text = "正在连接 ${SaveHubPrefs.serverUrl} ..."
            fragment.viewLifecycleOwner.lifecycleScope.launch {
                val res = withContext(Dispatchers.IO) {
                    runCatching {
                        SaveHubClient.healthCheck(SaveHubPrefs.serverUrl, SaveHubPrefs.authToken)
                    }
                }
                btnTest.isEnabled = true
                res.onSuccess { h ->
                    val deckStr = if (h.deckOnline) "Steam Deck 在线" else "Steam Deck 未在线"
                    statusText.text =
                        "✅ 连接成功 (v${h.version}) · 云端 ${h.gameCount} 款游戏 · 冲突 ${h.conflictCount} 个 · $deckStr"
                }.onFailure { err ->
                    statusText.text = "❌ 连接失败：${err.message}（请检查网络、Token 与 PC 服务端）"
                }
            }
        }

        btnSyncAll.setOnClickListener {
            applyInputs()
            btnSyncAll.isEnabled = false
            statusText.text = "正在执行全量双向对账..."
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

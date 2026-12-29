// SPDX-FileCopyrightText: Copyright 2026 SaveHub LAN Contributors
// SPDX-License-Identifier: GPL-3.0-or-later

package org.yuzu.yuzu_emu.savehub

import android.content.Context
import android.content.SharedPreferences
import kotlinx.coroutines.flow.MutableStateFlow
import org.yuzu.yuzu_emu.YuzuApplication

object SaveHubPrefs {
    private const val PREFS_NAME = "savehub_lan_prefs"
    private const val KEY_ENABLED = "enabled"
    private const val KEY_AUTO_SYNC_APP_START = "auto_sync_app_start"
    private const val KEY_SERVER_URL = "server_url"
    private const val KEY_FALLBACK_SERVER_URL = "fallback_server_url"
    private const val KEY_AUTH_TOKEN = "auth_token"
    private const val KEY_DEVICE_NAME = "device_name"
    private const val PREFIX_SYNCED_HASH = "synced_hash_"
    private const val PREFIX_CONFLICT_HASH = "conflict_hash_"

    // Overwritten at build time if custom URLs are passed to apply_savehub.py
    const val DEFAULT_SERVER_URL = "http://192.168.0.101:8765"
    const val DEFAULT_FALLBACK_SERVER_URL = ""

    val statusFlow = MutableStateFlow("")

    private fun prefs(): SharedPreferences {
        return YuzuApplication.appContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
    }

    var enabled: Boolean
        get() = prefs().getBoolean(KEY_ENABLED, true)
        set(value) {
            prefs().edit().putBoolean(KEY_ENABLED, value).apply()
            refreshStatusSummary()
        }

    var autoSyncOnAppStart: Boolean
        get() = prefs().getBoolean(KEY_AUTO_SYNC_APP_START, true)
        set(value) {
            prefs().edit().putBoolean(KEY_AUTO_SYNC_APP_START, value).apply()
        }

    var serverUrl: String
        get() = prefs().getString(KEY_SERVER_URL, DEFAULT_SERVER_URL)?.trim()?.trimEnd('/')
            ?: DEFAULT_SERVER_URL
        set(value) {
            prefs().edit().putString(KEY_SERVER_URL, value.trim().trimEnd('/')).apply()
            refreshStatusSummary()
        }

    var fallbackServerUrl: String
        get() = prefs().getString(KEY_FALLBACK_SERVER_URL, DEFAULT_FALLBACK_SERVER_URL)?.trim()?.trimEnd('/')
            ?: DEFAULT_FALLBACK_SERVER_URL
        set(value) {
            prefs().edit().putString(KEY_FALLBACK_SERVER_URL, value.trim().trimEnd('/')).apply()
            refreshStatusSummary()
        }

    fun configuredUrls(): List<String> {
        val out = ArrayList<String>(2)
        val primary = serverUrl
        if (primary.isNotBlank()) out.add(primary)
        val fallback = fallbackServerUrl
        if (fallback.isNotBlank() && !out.contains(fallback)) out.add(fallback)
        return out
    }

    var authToken: String
        get() = prefs().getString(KEY_AUTH_TOKEN, "")?.trim() ?: ""
        set(value) {
            prefs().edit().putString(KEY_AUTH_TOKEN, value.trim()).apply()
        }

    var deviceName: String
        get() = prefs().getString(KEY_DEVICE_NAME, "android")?.trim().orEmpty().ifEmpty { "android" }
        set(value) {
            val clean = value.trim().ifEmpty { "android" }
            prefs().edit().putString(KEY_DEVICE_NAME, clean).apply()
        }

    fun getLastSyncedHash(titleId: String): String {
        return prefs().getString(PREFIX_SYNCED_HASH + titleId.uppercase(), "") ?: ""
    }

    fun setLastSyncedHash(titleId: String, contentHash: String) {
        prefs().edit().putString(PREFIX_SYNCED_HASH + titleId.uppercase(), contentHash).apply()
    }

    fun getConflictedHash(titleId: String): String {
        return prefs().getString(PREFIX_CONFLICT_HASH + titleId.uppercase(), "") ?: ""
    }

    fun setConflictedHash(titleId: String, contentHash: String) {
        if (contentHash.isEmpty()) {
            prefs().edit().remove(PREFIX_CONFLICT_HASH + titleId.uppercase()).apply()
        } else {
            prefs().edit().putString(PREFIX_CONFLICT_HASH + titleId.uppercase(), contentHash).apply()
        }
    }

    fun refreshStatusSummary() {
        val urls = configuredUrls()
        statusFlow.value = when {
            !enabled -> "已关闭"
            urls.isEmpty() -> "未配置 PC 服务器地址"
            urls.size >= 2 -> "已开启 · 双地址自动切换"
            else -> "已开启 · ${urls[0]}"
        }
    }
}

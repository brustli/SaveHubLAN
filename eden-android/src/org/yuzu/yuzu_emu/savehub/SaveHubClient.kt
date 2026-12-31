// SPDX-FileCopyrightText: Copyright 2026 SaveHub LAN Contributors
// SPDX-License-Identifier: GPL-3.0-or-later

package org.yuzu.yuzu_emu.savehub

import okhttp3.MediaType.Companion.toMediaType
import okhttp3.MultipartBody
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.asRequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONObject
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.net.Proxy
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference

data class RemoteGame(
    val platform: String,
    val titleId: String,
    val displayName: String,
    val revision: Int,
    val contentHash: String,
    val sourceDevice: String,
    val status: String,
    val ignored: Boolean,
    val archived: Boolean
)

data class HealthSummary(
    val version: String,
    val gameCount: Int,
    val conflictCount: Int,
    val deckOnline: Boolean,
    val activeUrl: String = ""
)

data class DownloadInfo(
    val contentHash: String,
    val revision: Int
)

data class UploadOutcome(
    val outcome: String,
    val revision: Int,
    val contentHash: String,
    val displayName: String
)

/**
 * Direct-LAN HTTP client for SaveHub LAN PC server.
 * Explicitly sets Proxy.NO_PROXY so phone VPN proxies do not hijack 192.168.x.x LAN traffic.
 */
object SaveHubClient {
    private val fastClient: OkHttpClient = OkHttpClient.Builder()
        .proxy(Proxy.NO_PROXY)
        .connectTimeout(3, TimeUnit.SECONDS)
        .readTimeout(6, TimeUnit.SECONDS)
        .writeTimeout(15, TimeUnit.SECONDS)
        .build()

    private val transferClient: OkHttpClient = OkHttpClient.Builder()
        .proxy(Proxy.NO_PROXY)
        .connectTimeout(5, TimeUnit.SECONDS)
        .readTimeout(45, TimeUnit.SECONDS)
        .writeTimeout(90, TimeUnit.SECONDS)
        .build()

    private fun Request.Builder.withAuth(token: String): Request.Builder {
        if (token.isNotBlank()) {
            header("Authorization", "Bearer $token")
        }
        return this
    }

    fun healthCheck(baseUrl: String, token: String): HealthSummary {
        val cleanUrl = baseUrl.trimEnd('/')
        val url = "$cleanUrl/api/health"
        val req = Request.Builder().url(url).get().withAuth(token).build()
        fastClient.newCall(req).execute().use { resp ->
            if (resp.code == 401) {
                throw IOException("HTTP 401 (auth_token 错误或未填写)")
            }
            if (!resp.isSuccessful) {
                throw IOException("HTTP ${resp.code}")
            }
            val obj = JSONObject(resp.body?.string().orEmpty())
            val deck = obj.optJSONObject("deck_agent")
            return HealthSummary(
                version = obj.optString("version", ""),
                gameCount = obj.optInt("game_count", 0),
                conflictCount = obj.optInt("conflict_count", 0),
                deckOnline = deck?.optBoolean("online", false) ?: false,
                activeUrl = cleanUrl
            )
        }
    }

    /**
     * Races all configured endpoints (e.g. LAN IP + Tailscale IP) in parallel and returns the
     * first healthy response immediately with zero timeout penalty for the unreachable route.
     */
    fun healthCheckAny(urls: List<String>, token: String): HealthSummary {
        val clean = urls.map { it.trim().trimEnd('/') }.filter { it.isNotBlank() }.distinct()
        if (clean.isEmpty()) throw IOException("请先填写 PC 服务端地址")
        if (clean.size == 1) return healthCheck(clean[0], token)

        val winner = AtomicReference<HealthSummary?>(null)
        val authErr = AtomicReference<IOException?>(null)
        val lastErr = AtomicReference<Exception?>(null)
        val doneOne = CountDownLatch(1)
        val doneAll = CountDownLatch(clean.size)

        for (candidate in clean) {
            Thread({
                try {
                    val res = healthCheck(candidate, token)
                    if (winner.compareAndSet(null, res)) {
                        doneOne.countDown()
                    }
                } catch (e: IOException) {
                    if (e.message?.contains("HTTP 401") == true) {
                        authErr.compareAndSet(null, e)
                    }
                    lastErr.set(e)
                } catch (e: Exception) {
                    lastErr.set(e)
                } finally {
                    doneAll.countDown()
                    if (doneAll.count == 0L) {
                        doneOne.countDown()
                    }
                }
            }, "SaveHubProbe").start()
        }

        doneOne.await(6, TimeUnit.SECONDS)
        winner.get()?.let { return it }
        doneAll.await(2, TimeUnit.SECONDS)
        winner.get()?.let { return it }
        authErr.get()?.let { throw it }
        throw lastErr.get() ?: IOException("所有地址均无法连接")
    }

    fun resolveReachableUrl(urls: List<String>, token: String): String {
        val clean = urls.map { it.trim().trimEnd('/') }.filter { it.isNotBlank() }.distinct()
        if (clean.isEmpty()) throw IOException("请先填写 PC 服务端地址")
        if (clean.size == 1) return clean[0]
        return healthCheckAny(clean, token).activeUrl
    }

    /**
     * Exchanges a 6-digit temporary pairing code (POST /api/pairing/claim, no auth_token required)
     * for full LAN URL, optional remote fallback URL, and auth_token.
     */
    fun claimPairingCode(urls: List<String>, rawCode: String): PairingConfig {
        val digits = rawCode.filter { it.isDigit() }
        if (digits.length != 6) {
            throw IOException("请输入 6 位数字配对码")
        }
        val clean = urls.map { SaveHubPairing.normalizeUrl(it) }.filter { it.isNotBlank() }.distinct()
        if (clean.isEmpty()) {
            throw IOException("使用 6 位数字配对码需先填写服务端地址（或直接扫码/粘贴 SHP1 配对串）")
        }

        val jsonBody = JSONObject().put("code", digits).toString()
        val mediaType = "application/json; charset=utf-8".toMediaType()
        var lastErr: Exception? = null

        for (baseUrl in clean) {
            val req = Request.Builder()
                .url("$baseUrl/api/pairing/claim")
                .post(jsonBody.toRequestBody(mediaType))
                .build()
            try {
                fastClient.newCall(req).execute().use { resp ->
                    val raw = resp.body?.string().orEmpty()
                    if (resp.isSuccessful) {
                        val obj = JSONObject(raw)
                        val lan = SaveHubPairing.normalizeUrl(obj.optString("lan_url", baseUrl))
                        val remote = SaveHubPairing.normalizeUrl(obj.optString("remote_url", ""))
                        val tok = obj.optString("auth_token", "").trim()
                        val name = obj.optString("device_name", "").trim()
                        return PairingConfig(
                            lanUrl = lan.ifBlank { baseUrl },
                            remoteUrl = remote,
                            authToken = tok,
                            serverName = name
                        )
                    }
                    val serverMsg = runCatching { JSONObject(raw).optString("error", "") }.getOrDefault("")
                    val errText = when (resp.code) {
                        401 -> serverMsg.ifBlank { "配对码不正确，请核对服务端屏幕数字" }
                        404 -> serverMsg.ifBlank { "当前无有效配对码或已过期，请先在服务端点生成" }
                        429 -> serverMsg.ifBlank { "连续输错次数过多，配对码已作废，请在服务端重新生成" }
                        else -> serverMsg.ifBlank { "HTTP ${resp.code}" }
                    }
                    // Server was reachable and rejected the code; stop trying fallback URLs.
                    throw IOException(errText)
                }
            } catch (e: IOException) {
                lastErr = e
                val msg = e.message.orEmpty()
                if (msg.contains("配对码") || msg.contains("HTTP 4")) {
                    throw e
                }
            }
        }
        throw lastErr ?: IOException("无法连接服务端，请检查地址与局域网/Tailscale 网络")
    }

    fun listGames(baseUrl: String, token: String): Map<String, RemoteGame> {
        val url = "${baseUrl.trimEnd('/')}/api/games?include_ignored=true&include_archived=true"
        val req = Request.Builder().url(url).get().withAuth(token).build()
        fastClient.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) {
                throw IOException("GET /api/games HTTP ${resp.code}")
            }
            val root = JSONObject(resp.body?.string().orEmpty())
            val arr = root.optJSONArray("games") ?: return emptyMap()
            val out = HashMap<String, RemoteGame>(arr.length())
            for (i in 0 until arr.length()) {
                val g = arr.getJSONObject(i)
                val platform = g.optString("platform", "eden")
                if (platform != "eden") continue
                val tid = g.optString("title_id", "").uppercase()
                if (tid.length != 16) continue
                val alias = g.optString("custom_alias", "")
                val display = alias.ifBlank { g.optString("display_name", tid) }
                out[tid] = RemoteGame(
                    platform = platform,
                    titleId = tid,
                    displayName = display,
                    revision = g.optInt("revision", 0),
                    contentHash = g.optString("content_hash", ""),
                    sourceDevice = g.optString("source_device", ""),
                    status = g.optString("status", "synced"),
                    ignored = g.optBoolean("ignored", false),
                    archived = g.optBoolean("archived", false)
                )
            }
            return out
        }
    }

    fun downloadFlat(baseUrl: String, token: String, titleId: String, dstZip: File): DownloadInfo {
        val url = "${baseUrl.trimEnd('/')}/api/games/eden/${titleId.uppercase()}/download?format=flat"
        val req = Request.Builder().url(url).get().withAuth(token).build()
        transferClient.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) {
                throw IOException("Download $titleId HTTP ${resp.code}")
            }
            val body = resp.body ?: throw IOException("Empty download body")
            dstZip.parentFile?.mkdirs()
            val tmp = File(dstZip.parentFile, "${dstZip.name}.dl.${System.nanoTime()}")
            try {
                body.byteStream().use { input ->
                    FileOutputStream(tmp).use { output ->
                        input.copyTo(output, bufferSize = 64 * 1024)
                    }
                }
                if (dstZip.exists()) dstZip.delete()
                if (!tmp.renameTo(dstZip)) {
                    tmp.copyTo(dstZip, overwrite = true)
                    tmp.delete()
                }
            } catch (e: Exception) {
                tmp.delete()
                throw e
            }
            return DownloadInfo(
                contentHash = resp.header("X-Content-Hash").orEmpty(),
                revision = resp.header("X-Revision")?.toIntOrNull() ?: 0
            )
        }
    }

    fun uploadGame(
        baseUrl: String,
        token: String,
        titleId: String,
        zipFile: File,
        sourceDevice: String,
        baseHash: String
    ): UploadOutcome {
        val url = "${baseUrl.trimEnd('/')}/api/games/eden/${titleId.uppercase()}/upload"
        val mb = MultipartBody.Builder().setType(MultipartBody.FORM)
            .addFormDataPart("source_device", sourceDevice)
        if (baseHash.isNotBlank()) {
            mb.addFormDataPart("base_hash", baseHash)
        }
        mb.addFormDataPart(
            "file",
            "${titleId.uppercase()}.zip",
            zipFile.asRequestBody("application/zip".toMediaType())
        )
        val req = Request.Builder()
            .url(url)
            .post(mb.build())
            .withAuth(token)
            .build()

        transferClient.newCall(req).execute().use { resp ->
            val raw = resp.body?.string().orEmpty()
            if (resp.code != 200 && resp.code != 201 && resp.code != 409) {
                throw IOException("Upload $titleId HTTP ${resp.code}: ${raw.take(160)}")
            }
            val obj = JSONObject(raw)
            val game = obj.optJSONObject("game")
            val outcome = if (resp.code == 409) "conflict" else obj.optString("outcome", "fast_forward")
            return UploadOutcome(
                outcome = outcome,
                revision = game?.optInt("revision", 0) ?: 0,
                contentHash = game?.optString("content_hash", "") ?: "",
                displayName = game?.optString("custom_alias", "").orEmpty()
                    .ifBlank { game?.optString("display_name", titleId) ?: titleId }
            )
        }
    }
}

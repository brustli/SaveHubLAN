// SPDX-FileCopyrightText: Copyright 2026 SaveHub LAN Contributors
// SPDX-License-Identifier: GPL-3.0-or-later

package org.yuzu.yuzu_emu.savehub

import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.widget.Toast
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import org.yuzu.yuzu_emu.NativeLibrary
import org.yuzu.yuzu_emu.YuzuApplication
import org.yuzu.yuzu_emu.model.Game
import org.yuzu.yuzu_emu.utils.DirectoryInitialization
import org.yuzu.yuzu_emu.utils.Log
import org.yuzu.yuzu_emu.utils.NativeConfig
import java.io.File
import java.math.BigInteger
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong

data class FullSyncSummary(
    val pulled: Int,
    val pushed: Int,
    val conflicts: Int,
    val skipped: Int
)

/**
 * Coordinates automatic SaveHub LAN synchronization directly inside Eden Android's lifecycle:
 *  - Pre-launch: runs on NativeEmulation thread BEFORE C++ NativeLibrary.run mounts saves.
 *  - Post-exit:  runs asynchronously right AFTER NativeLibrary.run exits while Eden is foreground.
 */
object SaveHubSyncManager {
    private val mainHandler = Handler(Looper.getMainLooper())
    private val ioScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val syncLock = Any()
    private val emulationActive = AtomicBoolean(false)
    private val lastForegroundSyncMs = AtomicLong(0L)

    private const val FOREGROUND_SYNC_COOLDOWN_MS = 15_000L
    private const val ZERO_ACCOUNT_DIR = "0000000000000000"
    private const val DEVICE_USER_ID = "00000000000000000000000000000000"

    init {
        SaveHubPrefs.refreshStatusSummary()
    }

    /**
     * Synchronous pre-launch pull invoked on NativeEmulation background thread right before
     * NativeLibrary.run(). Fails open quickly (<2s timeout) when offline so gameplay never stalls.
     */
    fun syncBeforeLaunch(game: Game?) {
        emulationActive.set(true)
        if (game == null || !SaveHubPrefs.enabled) return
        val urls = SaveHubPrefs.configuredUrls()
        if (urls.isEmpty()) return
        val titleId = normalizeGameTitleId(game) ?: return

        synchronized(syncLock) {
            try {
                val saveDir = resolveSaveDir(game, titleId) ?: return
                val token = SaveHubPrefs.authToken
                val baseUrl = SaveHubClient.resolveReachableUrl(urls, token)
                val remoteMap = SaveHubClient.listGames(baseUrl, token)
                val remote = remoteMap[titleId]

                if (remote != null) {
                    if (remote.ignored || remote.archived) {
                        Log.info("[SaveHub] Skipping ignored/archived game $titleId")
                        return
                    }
                    if (remote.status == "conflict") {
                        showToast("SaveHub: ${remote.displayName} 存在未裁决冲突，请前往网页处理")
                        return
                    }
                    if (remote.revision > 0 && remote.contentHash.isNotBlank()) {
                        val localHash = SaveHubCryptoAndZip.hashDir(saveDir)
                        val lastSynced = SaveHubPrefs.getLastSyncedHash(titleId)

                        if (localHash == remote.contentHash) {
                            if (lastSynced != remote.contentHash) {
                                SaveHubPrefs.setLastSyncedHash(titleId, remote.contentHash)
                            }
                            return
                        }

                        if (localHash == null || localHash == lastSynced) {
                            // Safe fast-forward pull into local saveDir before game boots!
                            val tmpZip = File(
                                YuzuApplication.appContext.cacheDir,
                                "savehub_pull_$titleId.zip"
                            )
                            try {
                                val dl = SaveHubClient.downloadFlat(baseUrl, token, titleId, tmpZip)
                                val expected = dl.contentHash.ifBlank { remote.contentHash }
                                val backupDir = backupDirFor(titleId)
                                SaveHubCryptoAndZip.extractFlatZipAtomically(
                                    zipFile = tmpZip,
                                    targetDir = saveDir,
                                    backupDir = backupDir,
                                    expectedHash = expected
                                )
                                SaveHubPrefs.setLastSyncedHash(titleId, expected)
                                SaveHubPrefs.setConflictedHash(titleId, "")
                                val devLabel = friendlyDevice(remote.sourceDevice)
                                Log.info("[SaveHub] Pulled $titleId rev${remote.revision} before launch")
                                showToast("SaveHub: 已拉取最新存档 (rev${remote.revision} · $devLabel)")
                            } finally {
                                tmpZip.delete()
                            }
                            return
                        }

                        // Local has uncommitted changes AND remote is different -> NEVER overwrite!
                        // Push local so PC Vault isolates CONFLICT safely, then launch with local progress intact.
                        Log.warning("[SaveHub] Uncommitted local progress for $titleId before launch; pushing conflict")
                        pushDirLocked(baseUrl, token, titleId, saveDir, localHash, lastSynced)
                        return
                    }
                } else {
                    // Game not yet in Vault: if local already has a save, push initial rev1 cleanly.
                    val localHash = SaveHubCryptoAndZip.hashDir(saveDir)
                    if (localHash != null) {
                        pushDirLocked(baseUrl, token, titleId, saveDir, localHash, "")
                    }
                }
            } catch (e: Exception) {
                // Offline or PC asleep -> fail open cleanly so the game launches without delay!
                Log.info("[SaveHub] Pre-launch sync skipped (offline or unreachable): ${e.message}")
            }
        }
    }

    /**
     * Asynchronous post-exit push triggered immediately after NativeLibrary.run() returns.
     * Runs on application IO scope so UI return is instant while Eden remains foreground.
     */
    fun syncAfterExitAsync(game: Game?) {
        emulationActive.set(false)
        if (game == null || !SaveHubPrefs.enabled) return
        val urls = SaveHubPrefs.configuredUrls()
        if (urls.isEmpty()) return
        val titleId = normalizeGameTitleId(game) ?: return
        val saveDir = resolveSaveDir(game, titleId) ?: return

        ioScope.launch {
            // Brief settle pause to guarantee OS page cache flush after native emulation stops.
            try {
                Thread.sleep(400)
            } catch (_: InterruptedException) {
            }
            synchronized(syncLock) {
                try {
                    val localHash = SaveHubCryptoAndZip.hashDir(saveDir)
                    if (localHash == null) {
                        // Anti-deletion guard: never wipe cloud if local save folder is empty.
                        return@synchronized
                    }
                    val lastSynced = SaveHubPrefs.getLastSyncedHash(titleId)
                    if (localHash == lastSynced) {
                        Log.info("[SaveHub] No save changes after exit for $titleId")
                        return@synchronized
                    }
                    val token = SaveHubPrefs.authToken
                    val baseUrl = SaveHubClient.resolveReachableUrl(urls, token)
                    // Respect ignored/archived flags if server is reachable.
                    val remoteMap = runCatching { SaveHubClient.listGames(baseUrl, token) }.getOrNull()
                    val remote = remoteMap?.get(titleId)
                    if (remote != null && (remote.ignored || remote.archived)) {
                        return@synchronized
                    }
                    pushDirLocked(baseUrl, token, titleId, saveDir, localHash, lastSynced)
                } catch (e: Exception) {
                    Log.warning("[SaveHub] Post-exit upload failed for $titleId: ${e.message}")
                    showToast("SaveHub: 暂未连上 PC，存档保留在本地（下次连网自动补传）")
                }
            }
        }
    }

    /**
     * Silent background sync triggered when MainActivity enters foreground (app open / resume).
     * Automatically pushes offline saves made away from home and pre-pulls newer saves from PC/Deck.
     * Completely silent when offline or when everything is already up to date.
     */
    fun syncOnAppForegroundAsync() {
        if (!SaveHubPrefs.enabled || !SaveHubPrefs.autoSyncOnAppStart) return
        if (SaveHubPrefs.configuredUrls().isEmpty()) return
        if (emulationActive.get()) return

        val now = SystemClock.elapsedRealtime()
        val prev = lastForegroundSyncMs.get()
        if (prev > 0L && now - prev < FOREGROUND_SYNC_COOLDOWN_MS) return
        if (!lastForegroundSyncMs.compareAndSet(prev, now)) return

        ioScope.launch {
            try {
                // Brief settle pause so post-exit upload runs first on return from game,
                // and wait up to 5s for DirectoryInitialization on cold start.
                Thread.sleep(900)
                var waited = 0
                while (!DirectoryInitialization.areDirectoriesReady && waited < 5000) {
                    Thread.sleep(250)
                    waited += 250
                }
            } catch (_: InterruptedException) {
                return@launch
            }
            if (!DirectoryInitialization.areDirectoriesReady || emulationActive.get()) return@launch
            try {
                val summary = syncAllNow()
                val parts = ArrayList<String>(3)
                if (summary.pushed > 0) parts.add("上传 ${summary.pushed} 个")
                if (summary.pulled > 0) parts.add("拉取 ${summary.pulled} 个")
                if (summary.conflicts > 0) parts.add("冲突 ${summary.conflicts} 个（请前往网页裁决）")
                if (parts.isNotEmpty()) {
                    showToast("SaveHub 自动同步：${parts.joinToString(" · ")}")
                }
            } catch (e: Exception) {
                // Offline or PC asleep: fail silently without disturbing app launch.
                Log.info("[SaveHub] Foreground auto-sync skipped: ${e.message}")
            }
        }
    }

    /**
     * Full bidirectional sync for all local and remote Eden games (callable from Settings dialog).
     */
    fun syncAllNow(): FullSyncSummary {
        val urls = SaveHubPrefs.configuredUrls()
        if (urls.isEmpty()) throw IllegalStateException("请先填写 PC 服务端地址")
        val token = SaveHubPrefs.authToken

        synchronized(syncLock) {
            val baseUrl = SaveHubClient.resolveReachableUrl(urls, token)
            val remoteMap = SaveHubClient.listGames(baseUrl, token)

            var pulled = 0
            var pushed = 0
            var conflicts = 0
            var skipped = 0

            // 1. Push local games that are new or modified.
            val localDirs = collectLocalSaveDirs()

            for ((tid, dir) in localDirs) {
                val rg = remoteMap[tid]
                if (rg != null && (rg.ignored || rg.archived)) {
                    skipped++
                    continue
                }
                val localHash = SaveHubCryptoAndZip.hashDir(dir) ?: continue
                val lastSynced = SaveHubPrefs.getLastSyncedHash(tid)
                if (localHash == lastSynced && rg != null) continue
                if (rg != null && localHash == rg.contentHash) {
                    SaveHubPrefs.setLastSyncedHash(tid, localHash)
                    SaveHubPrefs.setConflictedHash(tid, "")
                    continue
                }
                if (SaveHubPrefs.getConflictedHash(tid) == localHash) {
                    skipped++
                    continue
                }

                val tmpZip = File(YuzuApplication.appContext.cacheDir, "savehub_push_$tid.zip")
                try {
                    SaveHubCryptoAndZip.packDirToFlatZip(dir, tmpZip) ?: continue
                    val res = SaveHubClient.uploadGame(
                        baseUrl,
                        token,
                        tid,
                        tmpZip,
                        SaveHubPrefs.deviceName,
                        lastSynced
                    )
                    when (res.outcome) {
                        "conflict" -> {
                            SaveHubPrefs.setConflictedHash(tid, localHash)
                            conflicts++
                        }
                        "noop" -> {
                            SaveHubPrefs.setLastSyncedHash(tid, res.contentHash.ifBlank { localHash })
                        }
                        else -> {
                            SaveHubPrefs.setLastSyncedHash(tid, res.contentHash.ifBlank { localHash })
                            SaveHubPrefs.setConflictedHash(tid, "")
                            pushed++
                        }
                    }
                } finally {
                    tmpZip.delete()
                }
            }

            // 2. Refresh remote list and pull any synced remote games ahead of local.
            val latestRemote = SaveHubClient.listGames(baseUrl, token)
            for ((tid, rg) in latestRemote) {
                if (rg.ignored || rg.archived || rg.status != "synced" || rg.revision == 0 || rg.contentHash.isBlank()) {
                    skipped++
                    continue
                }
                val targetDir = resolveSaveDirForTitleId(tid)
                if (targetDir == null) {
                    skipped++
                    continue
                }
                val localHash = SaveHubCryptoAndZip.hashDir(targetDir)
                val lastSynced = SaveHubPrefs.getLastSyncedHash(tid)
                if (localHash == rg.contentHash) {
                    SaveHubPrefs.setLastSyncedHash(tid, rg.contentHash)
                    continue
                }
                if (localHash != null && localHash != lastSynced) {
                    // Already pushed as conflict above or unsynced local edit.
                    continue
                }
                val tmpZip = File(YuzuApplication.appContext.cacheDir, "savehub_pull_$tid.zip")
                try {
                    val dl = SaveHubClient.downloadFlat(baseUrl, token, tid, tmpZip)
                    val expected = dl.contentHash.ifBlank { rg.contentHash }
                    SaveHubCryptoAndZip.extractFlatZipAtomically(
                        zipFile = tmpZip,
                        targetDir = targetDir,
                        backupDir = backupDirFor(tid),
                        expectedHash = expected
                    )
                    SaveHubPrefs.setLastSyncedHash(tid, expected)
                    SaveHubPrefs.setConflictedHash(tid, "")
                    pulled++
                } finally {
                    tmpZip.delete()
                }
            }

            return FullSyncSummary(pulled = pulled, pushed = pushed, conflicts = conflicts, skipped = skipped)
        }
    }

    private fun pushDirLocked(
        baseUrl: String,
        token: String,
        titleId: String,
        saveDir: File,
        localHash: String,
        baseHash: String
    ) {
        if (SaveHubPrefs.getConflictedHash(titleId) == localHash) {
            showToast("SaveHub: 存在未解决冲突，请打开网页端比对裁决")
            return
        }
        val tmpZip = File(YuzuApplication.appContext.cacheDir, "savehub_push_$titleId.zip")
        try {
            SaveHubCryptoAndZip.packDirToFlatZip(saveDir, tmpZip) ?: return
            val res = SaveHubClient.uploadGame(
                baseUrl = baseUrl,
                token = token,
                titleId = titleId,
                zipFile = tmpZip,
                sourceDevice = SaveHubPrefs.deviceName,
                baseHash = baseHash
            )
            when (res.outcome) {
                "conflict" -> {
                    SaveHubPrefs.setConflictedHash(titleId, localHash)
                    Log.warning("[SaveHub] Conflict detected while uploading $titleId")
                    showToast("SaveHub: 检测到双端冲突（已安全隔离），请前往网页裁决")
                }
                "noop" -> {
                    SaveHubPrefs.setLastSyncedHash(titleId, res.contentHash.ifBlank { localHash })
                    SaveHubPrefs.setConflictedHash(titleId, "")
                }
                else -> {
                    SaveHubPrefs.setLastSyncedHash(titleId, res.contentHash.ifBlank { localHash })
                    SaveHubPrefs.setConflictedHash(titleId, "")
                    Log.info("[SaveHub] Uploaded $titleId -> rev${res.revision}")
                    showToast("SaveHub: 已自动上传 ${res.displayName} (rev${res.revision})")
                }
            }
        } finally {
            tmpZip.delete()
        }
    }

    private fun normalizeGameTitleId(game: Game): String? {
        val hex = game.programIdHex.trim().uppercase()
        if (SaveHubCryptoAndZip.isValidTitleId(hex)) return hex
        val longVal = game.programId.toLongOrNull() ?: return null
        if (longVal == 0L) return null
        val padded = longVal.toULong().toString(16).uppercase().padStart(16, '0')
        return if (SaveHubCryptoAndZip.isValidTitleId(padded)) padded else null
    }

    private fun resolveSaveDir(game: Game, titleId: String): File? {
        val rel = runCatching { NativeLibrary.getSavePath(game.programId) }.getOrDefault("")
        val root = runCatching { NativeConfig.getSaveDir() }.getOrDefault("")
        if (root.isNotBlank() && rel.isNotBlank()) {
            return File(root + rel)
        }
        return resolveSaveDirForTitleId(titleId)
    }

    private fun resolveSaveDirForTitleId(titleId: String): File? {
        val root = runCatching { NativeConfig.getSaveDir() }.getOrDefault("")
        if (root.isNotBlank()) {
            val decProgramId = runCatching { BigInteger(titleId, 16).toString() }.getOrDefault("")
            if (decProgramId.isNotBlank()) {
                val rel = runCatching { NativeLibrary.getSavePath(decProgramId) }.getOrDefault("")
                if (rel.isNotBlank()) {
                    return File(root + rel)
                }
            }
        }
        val userRoot = detectActiveUserSaveRoot() ?: return null
        return File(userRoot, titleId)
    }

    private fun collectLocalSaveDirs(): Map<String, File> {
        val result = LinkedHashMap<String, File>()
        val roots = ArrayList<File>()
        val base = runCatching { NativeConfig.getSaveDir() }.getOrDefault("")
        if (base.isNotBlank()) {
            val oldRel = runCatching { NativeLibrary.getDefaultProfileSaveDataRoot(false) }.getOrDefault("")
            if (oldRel.isNotBlank()) roots.add(File(base + oldRel))
            val futureRel = runCatching { NativeLibrary.getDefaultProfileSaveDataRoot(true) }.getOrDefault("")
            if (futureRel.isNotBlank()) roots.add(File(base + futureRel))
        }
        detectActiveUserSaveRoot()?.let { roots.add(it) }

        val seenCanonical = HashSet<String>()
        for (root in roots) {
            if (!root.exists() || !root.isDirectory) continue
            val canon = runCatching { root.canonicalPath }.getOrDefault(root.absolutePath)
            if (!seenCanonical.add(canon)) continue
            val dirs = root.listFiles { f ->
                f.isDirectory && SaveHubCryptoAndZip.isValidTitleId(f.name)
            } ?: continue
            for (d in dirs) {
                val tid = d.name.uppercase()
                if (!result.containsKey(tid)) {
                    result[tid] = d
                }
            }
        }
        return result
    }

    private fun detectActiveUserSaveRoot(): File? {
        val base = runCatching { NativeConfig.getSaveDir() }.getOrDefault("")
        if (base.isBlank()) return null
        val oldRel = runCatching { NativeLibrary.getDefaultProfileSaveDataRoot(false) }.getOrDefault("")
        if (oldRel.isNotBlank()) {
            val f = File(base + oldRel)
            if (f.exists() && f.isDirectory) return f
        }
        val accountDir = File(base, "user/save/$ZERO_ACCOUNT_DIR")
        if (!accountDir.exists() || !accountDir.isDirectory) return null
        val candidates = accountDir.listFiles { f ->
            f.isDirectory &&
                f.name.length == 32 &&
                f.name.all { it.isDigit() || it in 'a'..'f' || it in 'A'..'F' } &&
                !f.name.equals(DEVICE_USER_ID, ignoreCase = true)
        } ?: return null
        if (candidates.isEmpty()) return null
        return candidates.maxByOrNull { it.lastModified() }
    }

    private fun backupDirFor(titleId: String): File {
        return File(YuzuApplication.appContext.cacheDir, "savehub_backups/$titleId")
    }

    private fun friendlyDevice(dev: String): String {
        val d = dev.lowercase()
        return when {
            d.contains("deck") -> "Steam Deck"
            d.contains("android") -> "Android"
            d == "pc" || d.contains("win") -> "PC"
            d.isBlank() -> "云端"
            else -> dev
        }
    }

    private fun showToast(message: String) {
        mainHandler.post {
            Toast.makeText(YuzuApplication.appContext, message, Toast.LENGTH_LONG).show()
        }
    }
}

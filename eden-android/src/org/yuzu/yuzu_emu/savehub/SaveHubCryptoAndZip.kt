// SPDX-FileCopyrightText: Copyright 2026 SaveHub LAN Contributors
// SPDX-License-Identifier: GPL-3.0-or-later

package org.yuzu.yuzu_emu.savehub

import java.io.BufferedOutputStream
import java.io.File
import java.io.FileInputStream
import java.io.FileOutputStream
import java.io.IOException
import java.security.MessageDigest
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.zip.Deflater
import java.util.zip.ZipEntry
import java.util.zip.ZipFile
import java.util.zip.ZipOutputStream

/**
 * Deterministic SHA-256 directory hashing and atomic flat ZIP packaging/extraction.
 * Matches SaveHub LAN Go server `internal/hash/hash.go` byte-for-byte.
 */
object SaveHubCryptoAndZip {
    private val TITLE_ID_REGEX = Regex("^[0-9A-Fa-f]{16}$")

    fun isValidTitleId(id: String): Boolean = TITLE_ID_REGEX.matches(id.trim())

    fun shouldIgnorePath(rawPath: String): Boolean {
        val p = rawPath.replace('\\', '/').trim()
        if (p.isEmpty() || p.endsWith("/")) return true
        val parts = p.split('/')
        for (seg in parts) {
            if (seg.equals("__MACOSX", ignoreCase = true)) return true
        }
        val base = parts.last().lowercase(Locale.ROOT)
        return base.isEmpty() ||
            base == ".ds_store" ||
            base == "thumbs.db" ||
            base == "desktop.ini" ||
            base.startsWith("._")
    }

    fun normalizeRelPath(rawPath: String): String {
        if (rawPath.indexOf('\u0000') >= 0) {
            throw IOException("Null byte in path: $rawPath")
        }
        val p = rawPath.replace('\\', '/')
        if (p.startsWith("/")) {
            throw IOException("Absolute path rejected: $rawPath")
        }
        if (p.length >= 2 && p[1] == ':' && p[0].isLetter()) {
            throw IOException("Drive path rejected: $rawPath")
        }
        val cleanSegs = ArrayList<String>()
        for (seg in p.split('/')) {
            if (seg.isEmpty() || seg == ".") continue
            if (seg == "..") throw IOException("Path traversal rejected: $rawPath")
            cleanSegs.add(seg)
        }
        if (cleanSegs.isEmpty()) throw IOException("Empty relative path: $rawPath")
        return cleanSegs.joinToString("/")
    }

    private data class DiskEntry(
        val relPath: String,
        val pathUtf8: ByteArray,
        val file: File
    )

    private fun collectValidFiles(dir: File): List<DiskEntry> {
        if (!dir.exists() || !dir.isDirectory) return emptyList()
        val list = ArrayList<DiskEntry>()
        dir.walkTopDown().forEach { f ->
            if (f.isDirectory) return@forEach
            val relRaw = f.relativeTo(dir).path.replace('\\', '/')
            if (shouldIgnorePath(relRaw)) return@forEach
            val norm = normalizeRelPath(relRaw)
            list.add(DiskEntry(norm, norm.toByteArray(Charsets.UTF_8), f))
        }
        // Sort by UTF-8 byte order to match Go string `<` identically.
        list.sortWith { a, b -> compareUnsignedBytes(a.pathUtf8, b.pathUtf8) }
        return list
    }

    private fun compareUnsignedBytes(a: ByteArray, b: ByteArray): Int {
        val minLen = minOf(a.size, b.size)
        for (i in 0 until minLen) {
            val av = a[i].toInt() and 0xFF
            val bv = b[i].toInt() and 0xFF
            if (av != bv) return av - bv
        }
        return a.size - b.size
    }

    /**
     * Computes deterministic content_hash ("sha256:<hex>") identical to Go `hash.HashDir`.
     * Returns null when the directory does not exist or contains zero valid save files.
     */
    fun hashDir(dir: File): String? {
        val entries = collectValidFiles(dir)
        if (entries.isEmpty()) return null

        val md = MessageDigest.getInstance("SHA-256")
        val buf = ByteArray(64 * 1024)
        for (entry in entries) {
            val size = entry.file.length()
            val header = "${entry.pathUtf8.size}:${entry.relPath}\u0000$size\u0000"
                .toByteArray(Charsets.UTF_8)
            md.update(header)
            FileInputStream(entry.file).use { fis ->
                while (true) {
                    val n = fis.read(buf)
                    if (n <= 0) break
                    md.update(buf, 0, n)
                }
            }
        }
        return formatDigest(md.digest())
    }

    /**
     * Packs a local save directory into a canonical flat Deflate (BestSpeed) ZIP and returns
     * its deterministic content_hash, or null if the directory has no valid files.
     */
    fun packDirToFlatZip(srcDir: File, dstZip: File): String? {
        val entries = collectValidFiles(srcDir)
        if (entries.isEmpty()) return null

        dstZip.parentFile?.mkdirs()
        val tmpZip = File(dstZip.parentFile, "${dstZip.name}.tmp.${System.nanoTime()}")
        val md = MessageDigest.getInstance("SHA-256")
        val buf = ByteArray(64 * 1024)

        try {
            ZipOutputStream(BufferedOutputStream(FileOutputStream(tmpZip))).use { zos ->
                zos.setLevel(Deflater.BEST_SPEED)
                for (entry in entries) {
                    val size = entry.file.length()
                    val header = "${entry.pathUtf8.size}:${entry.relPath}\u0000$size\u0000"
                        .toByteArray(Charsets.UTF_8)
                    md.update(header)

                    val ze = ZipEntry(entry.relPath)
                    ze.time = entry.file.lastModified()
                    zos.putNextEntry(ze)
                    FileInputStream(entry.file).use { fis ->
                        while (true) {
                            val n = fis.read(buf)
                            if (n <= 0) break
                            md.update(buf, 0, n)
                            zos.write(buf, 0, n)
                        }
                    }
                    zos.closeEntry()
                }
            }
            if (dstZip.exists()) dstZip.delete()
            if (!tmpZip.renameTo(dstZip)) {
                tmpZip.copyTo(dstZip, overwrite = true)
                tmpZip.delete()
            }
            return formatDigest(md.digest())
        } catch (e: Exception) {
            tmpZip.delete()
            throw e
        }
    }

    /**
     * Extracts a flat ZIP into a sibling staging directory, verifies content_hash BEFORE
     * touching targetDir, backs up existing local saves, and swaps atomically.
     */
    fun extractFlatZipAtomically(
        zipFile: File,
        targetDir: File,
        backupDir: File,
        expectedHash: String?,
        maxBackups: Int = 5
    ) {
        val parent = targetDir.parentFile ?: throw IOException("Target dir has no parent: $targetDir")
        parent.mkdirs()

        val stagingDir = File(parent, ".savehub-staging-${System.nanoTime()}")
        stagingDir.mkdirs()
        val canonicalStaging = stagingDir.canonicalPath

        try {
            var count = 0
            val buf = ByteArray(64 * 1024)
            ZipFile(zipFile).use { zf ->
                val entries = zf.entries()
                while (entries.hasMoreElements()) {
                    val ze = entries.nextElement()
                    if (ze.isDirectory || shouldIgnorePath(ze.name)) {
                        continue
                    }
                    val norm = normalizeRelPath(ze.name)
                    val outFile = File(stagingDir, norm)
                    if (!outFile.canonicalPath.startsWith(canonicalStaging + File.separator)) {
                        throw IOException("Zip Slip blocked: ${ze.name}")
                    }
                    outFile.parentFile?.mkdirs()
                    zf.getInputStream(ze).use { zis ->
                        BufferedOutputStream(FileOutputStream(outFile)).use { fos ->
                            while (true) {
                                val n = zis.read(buf)
                                if (n <= 0) break
                                fos.write(buf, 0, n)
                            }
                        }
                    }
                    if (ze.time > 0) {
                        outFile.setLastModified(ze.time)
                    }
                    count++
                }
            }

            if (count == 0) {
                throw IOException("Downloaded archive contains no valid save files")
            }

            if (!expectedHash.isNullOrBlank()) {
                val actualHash = hashDir(stagingDir)
                if (actualHash != expectedHash) {
                    throw IOException("Content hash mismatch: expected=$expectedHash actual=$actualHash")
                }
            }

            // Backup existing save before replacing.
            if (targetDir.exists() && targetDir.isDirectory) {
                runCatching { backupDirRolling(targetDir, backupDir, maxBackups) }
            }

            var oldDir: File? = null
            if (targetDir.exists()) {
                val moved = File(parent, ".savehub-old-${System.nanoTime()}")
                if (!targetDir.renameTo(moved)) {
                    throw IOException("Failed to move existing save dir aside: $targetDir")
                }
                oldDir = moved
            }

            if (!stagingDir.renameTo(targetDir)) {
                if (oldDir != null) {
                    oldDir.renameTo(targetDir)
                }
                throw IOException("Failed to swap staged save dir into place: $targetDir")
            }

            oldDir?.deleteRecursively()
        } catch (e: Exception) {
            stagingDir.deleteRecursively()
            throw e
        }
    }

    private fun backupDirRolling(srcDir: File, backupDir: File, maxBackups: Int) {
        if (collectValidFiles(srcDir).isEmpty()) return
        backupDir.mkdirs()
        val ts = SimpleDateFormat("yyyyMMdd_HHmmss", Locale.US).format(Date())
        val dst = File(backupDir, "${ts}_${System.nanoTime() % 10000}.zip")
        packDirToFlatZip(srcDir, dst)

        val zips = backupDir.listFiles { f -> f.isFile && f.name.endsWith(".zip", ignoreCase = true) }
            ?.sortedBy { it.name } ?: return
        var excess = zips.size - maxBackups
        var i = 0
        while (excess > 0 && i < zips.size) {
            zips[i].delete()
            excess--
            i++
        }
    }

    private fun formatDigest(digest: ByteArray): String {
        val sb = StringBuilder(7 + digest.size * 2)
        sb.append("sha256:")
        for (b in digest) {
            sb.append(String.format(Locale.US, "%02x", b.toInt() and 0xFF))
        }
        return sb.toString()
    }
}

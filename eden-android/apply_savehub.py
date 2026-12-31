#!/usr/bin/env python3
"""
Surgical, idempotent patcher that injects SaveHub LAN automatic cloud-save sync
into an upstream Eden Android source tree (zero C++ core edits).
"""

import argparse
import pathlib
import re
import shutil
import sys


def replace_once(content: str, target: str, replacement: str, label: str) -> str:
    if replacement in content:
        print(f"  [skip] already patched: {label}")
        return content
    count = content.count(target)
    if count != 1:
        raise RuntimeError(
            f"Patch anchor mismatch for {label}: expected 1 occurrence, found {count}"
        )
    print(f"  [ok]   patched: {label}")
    return content.replace(target, replacement, 1)


def copy_kotlin_sources(
    overlay_root: pathlib.Path,
    eden_root: pathlib.Path,
    default_server_url: str,
    default_fallback_url: str,
) -> None:
    src_dir = overlay_root / "src" / "org" / "yuzu" / "yuzu_emu" / "savehub"
    dst_dir = eden_root / "src" / "android" / "app" / "src" / "main" / "java" / "org" / "yuzu" / "yuzu_emu" / "savehub"
    dst_dir.mkdir(parents=True, exist_ok=True)
    for kt in sorted(src_dir.glob("*.kt")):
        text = kt.read_text(encoding="utf-8")
        if kt.name == "SaveHubPrefs.kt":
            if default_server_url:
                text = re.sub(
                    r'const val DEFAULT_SERVER_URL = "[^"]*"',
                    f'const val DEFAULT_SERVER_URL = "{default_server_url}"',
                    text,
                )
            if default_fallback_url:
                text = re.sub(
                    r'const val DEFAULT_FALLBACK_SERVER_URL = "[^"]*"',
                    f'const val DEFAULT_FALLBACK_SERVER_URL = "{default_fallback_url}"',
                    text,
                )
        (dst_dir / kt.name).write_text(text, encoding="utf-8")
        print(f"  [copy] {kt.name} -> {dst_dir.relative_to(eden_root)}")


def patch_gradle_dependencies(eden_root: pathlib.Path) -> None:
    gradle = eden_root / "src" / "android" / "app" / "build.gradle.kts"
    text = gradle.read_text(encoding="utf-8")
    dep = '    implementation("com.journeyapps:zxing-android-embedded:4.3.0")'
    if dep in text:
        print("  [skip] build.gradle.kts already has zxing-android-embedded")
        return
    text = replace_once(
        text,
        '    implementation("com.squareup.okhttp3:okhttp:4.12.0")',
        '    implementation("com.squareup.okhttp3:okhttp:4.12.0")\n' + dep,
        "build.gradle.kts zxing-android-embedded dependency",
    )
    gradle.write_text(text, encoding="utf-8")


def patch_proguard(eden_root: pathlib.Path) -> None:
    pg = eden_root / "src" / "android" / "app" / "proguard-rules.pro"
    if not pg.exists():
        print("  [skip] proguard-rules.pro not found")
        return
    text = pg.read_text(encoding="utf-8")
    if "com.journeyapps.barcodescanner" in text:
        print("  [skip] proguard-rules.pro already has ZXing keep rules")
        return
    rules = (
        "\n# SaveHub LAN offline QR scanner (zxing-android-embedded)\n"
        "-keep class com.google.zxing.** { *; }\n"
        "-keep class com.journeyapps.barcodescanner.** { *; }\n"
        "-dontwarn com.google.zxing.**\n"
        "-dontwarn com.journeyapps.barcodescanner.**\n"
    )
    pg.write_text(text.rstrip() + "\n" + rules, encoding="utf-8")
    print("  [ok]   added ZXing keep rules to proguard-rules.pro")


def patch_manifest(eden_root: pathlib.Path) -> None:
    manifest = eden_root / "src" / "android" / "app" / "src" / "main" / "AndroidManifest.xml"
    text = manifest.read_text(encoding="utf-8")

    # 1. Optional camera feature + permission (required="false" preserves camera-less handheld compatibility)
    if 'android.permission.CAMERA' not in text:
        text = replace_once(
            text,
            '    <uses-permission android:name="android.permission.INTERNET" />',
            '    <uses-feature android:name="android.hardware.camera" android:required="false" />\n'
            '    <uses-permission android:name="android.permission.CAMERA" />\n'
            '    <uses-permission android:name="android.permission.INTERNET" />',
            "AndroidManifest.xml CAMERA permission",
        )
    else:
        print("  [skip] AndroidManifest.xml already declares CAMERA permission")

    # 2. Allow LAN HTTP traffic (192.168.x.x / 100.x.y.z)
    if 'android:usesCleartextTraffic="true"' not in text:
        text = replace_once(
            text,
            'android:name="org.yuzu.yuzu_emu.YuzuApplication"',
            'android:name="org.yuzu.yuzu_emu.YuzuApplication"\n        android:usesCleartextTraffic="true"',
            "AndroidManifest.xml usesCleartextTraffic",
        )
    else:
        print("  [skip] AndroidManifest.xml already enables usesCleartextTraffic")

    # 3. Deep link savehub://pair on MainActivity so system camera can also launch pairing
    if 'android:scheme="savehub"' not in text:
        text = replace_once(
            text,
            '                <category android:name="android.intent.category.LEANBACK_LAUNCHER" />\n'
            '            </intent-filter>\n'
            '        </activity>',
            '                <category android:name="android.intent.category.LEANBACK_LAUNCHER" />\n'
            '            </intent-filter>\n'
            '            <intent-filter>\n'
            '                <action android:name="android.intent.action.VIEW" />\n'
            '                <category android:name="android.intent.category.DEFAULT" />\n'
            '                <category android:name="android.intent.category.BROWSABLE" />\n'
            '                <data android:scheme="savehub" android:host="pair" />\n'
            '            </intent-filter>\n'
            '        </activity>',
            "AndroidManifest.xml savehub://pair deep link",
        )
    else:
        print("  [skip] AndroidManifest.xml already has savehub://pair intent-filter")

    # 4. Explicit CaptureActivity declaration for compileSdk 36 manifest merger & fullSensor orientation
    if 'com.journeyapps.barcodescanner.CaptureActivity' not in text:
        text = replace_once(
            text,
            '    </application>',
            '        <activity\n'
            '            android:name="com.journeyapps.barcodescanner.CaptureActivity"\n'
            '            android:screenOrientation="fullSensor"\n'
            '            android:stateNotNeeded="true"\n'
            '            android:theme="@style/zxing_CaptureTheme"\n'
            '            tools:replace="screenOrientation" />\n\n'
            '    </application>',
            "AndroidManifest.xml ZXing CaptureActivity",
        )
    else:
        print("  [skip] AndroidManifest.xml already declares ZXing CaptureActivity")

    manifest.write_text(text, encoding="utf-8")


def patch_strings(eden_root: pathlib.Path) -> None:
    res_dir = eden_root / "src" / "android" / "app" / "src" / "main" / "res"
    en_strings = res_dir / "values" / "strings.xml"
    zh_strings = res_dir / "values-zh-rCN" / "strings.xml"

    en_block = (
        '    <string name="savehub_lan_title">SaveHub LAN Cloud Saves</string>\n'
        '    <string name="savehub_lan_description">Auto-sync saves with PC Vault &amp; Steam Deck over LAN</string>\n'
        "</resources>"
    )
    zh_block = (
        '    <string name="savehub_lan_title">SaveHub LAN 云存档</string>\n'
        '    <string name="savehub_lan_description">局域网自动同步 PC 与 Steam Deck 存档</string>\n'
        "</resources>"
    )

    for path, block, label in [
        (en_strings, en_block, "values/strings.xml"),
        (zh_strings, zh_block, "values-zh-rCN/strings.xml"),
    ]:
        if not path.exists():
            continue
        text = path.read_text(encoding="utf-8")
        if 'name="savehub_lan_title"' in text:
            print(f"  [skip] {label} already has SaveHub strings")
            continue
        idx = text.rfind("</resources>")
        if idx < 0:
            raise RuntimeError(f"Missing </resources> in {label}")
        text = text[:idx] + block + text[idx + len("</resources>"):]
        path.write_text(text, encoding="utf-8")
        print(f"  [ok]   added strings to {label}")


def patch_emulation_fragment(eden_root: pathlib.Path) -> None:
    ef = (
        eden_root
        / "src"
        / "android"
        / "app"
        / "src"
        / "main"
        / "java"
        / "org"
        / "yuzu"
        / "yuzu_emu"
        / "fragments"
        / "EmulationFragment.kt"
    )
    text = ef.read_text(encoding="utf-8")

    # 1. Pass Game instance into EmulationState.
    text = replace_once(
        text,
        "emulationState = EmulationState(game!!.path) {",
        "emulationState = EmulationState(game!!.path, game!!) {",
        "EmulationFragment EmulationState call site",
    )
    text = replace_once(
        text,
        "    private class EmulationState(\n        private val gamePath: String,\n        private val emulationCanStart: () -> Boolean",
        "    private class EmulationState(\n        private val gamePath: String,\n        private val game: Game,\n        private val emulationCanStart: () -> Boolean",
        "EmulationFragment EmulationState constructor",
    )

    # 2. Wrap NativeLibrary.run(gamePath, programIndex, true) with pre-launch pull and post-exit upload.
    text = replace_once(
        text,
        '                        NativeLibrary.run(gamePath, programIndex, true)',
        '                        org.yuzu.yuzu_emu.savehub.SaveHubSyncManager.syncBeforeLaunch(game)\n'
        '                        NativeLibrary.run(gamePath, programIndex, true)\n'
        '                        org.yuzu.yuzu_emu.savehub.SaveHubSyncManager.syncAfterExitAsync(game)',
        "EmulationFragment NativeLibrary.run sync hooks",
    )

    ef.write_text(text, encoding="utf-8")


def patch_home_settings(eden_root: pathlib.Path) -> None:
    hsf = (
        eden_root
        / "src"
        / "android"
        / "app"
        / "src"
        / "main"
        / "java"
        / "org"
        / "yuzu"
        / "yuzu_emu"
        / "fragments"
        / "HomeSettingsFragment.kt"
    )
    text = hsf.read_text(encoding="utf-8")

    anchor = "        val optionsList: MutableList<HomeSetting> = mutableListOf<HomeSetting>().apply {\n"
    insertion = (
        anchor
        + "            add(\n"
        + "                HomeSetting(\n"
        + "                    R.string.savehub_lan_title,\n"
        + "                    R.string.savehub_lan_description,\n"
        + "                    R.drawable.ic_network,\n"
        + "                    {\n"
        + "                        org.yuzu.yuzu_emu.savehub.SaveHubSettingsDialog.show(this@HomeSettingsFragment)\n"
        + "                    },\n"
        + "                    { true },\n"
        + "                    0,\n"
        + "                    0,\n"
        + "                    org.yuzu.yuzu_emu.savehub.SaveHubPrefs.statusFlow\n"
        + "                )\n"
        + "            )\n"
    )
    if "SaveHubSettingsDialog.show" not in text:
        text = replace_once(text, anchor, insertion, "HomeSettingsFragment SaveHub entry")
    else:
        print("  [skip] HomeSettingsFragment already has SaveHub entry")

    resume_anchor = "        LosslessScalingHelper.refreshStatus()"
    resume_rep = (
        "        LosslessScalingHelper.refreshStatus()\n"
        "        org.yuzu.yuzu_emu.savehub.SaveHubPrefs.refreshStatusSummary()"
    )
    if "SaveHubPrefs.refreshStatusSummary()" not in text:
        text = replace_once(text, resume_anchor, resume_rep, "HomeSettingsFragment onResume refresh")

    hsf.write_text(text, encoding="utf-8")


def patch_main_activity(eden_root: pathlib.Path) -> None:
    ma = (
        eden_root
        / "src"
        / "android"
        / "app"
        / "src"
        / "main"
        / "java"
        / "org"
        / "yuzu"
        / "yuzu_emu"
        / "ui"
        / "main"
        / "MainActivity.kt"
    )
    text = ma.read_text(encoding="utf-8")

    # 1. Bind offline QR scanner launcher & handle cold-start savehub://pair deep link in onCreate
    create_anchor = "        setInsets()\n        applyFullscreenPreference()"
    create_rep = (
        "        setInsets()\n"
        "        applyFullscreenPreference()\n"
        "        org.yuzu.yuzu_emu.savehub.SaveHubPairing.bindScanner(this) { options ->\n"
        "            saveHubQrScanner.launch(options)\n"
        "        }\n"
        "        org.yuzu.yuzu_emu.savehub.SaveHubPairing.handlePairingIntent(this, intent)"
    )
    text = replace_once(text, create_anchor, create_rep, "MainActivity onCreate SaveHub pairing bind")

    # 2. Foreground auto-sync on app open/resume
    resume_anchor = "        super.onResume()\n        applyFullscreenPreference()"
    resume_rep = (
        "        super.onResume()\n"
        "        applyFullscreenPreference()\n"
        "        org.yuzu.yuzu_emu.savehub.SaveHubSyncManager.syncOnAppForegroundAsync()"
    )
    text = replace_once(text, resume_anchor, resume_rep, "MainActivity onResume foreground auto-sync")

    # 3. Register ScanContract launcher & handle warm-start savehub://pair deep link via onNewIntent
    if "val saveHubQrScanner = registerForActivityResult" not in text:
        end_idx = text.rfind("}")
        if end_idx < 0:
            raise RuntimeError("Missing closing brace in MainActivity.kt")
        addition = (
            "\n    val saveHubQrScanner = registerForActivityResult(\n"
            "        com.journeyapps.barcodescanner.ScanContract()\n"
            "    ) { result ->\n"
            "        org.yuzu.yuzu_emu.savehub.SaveHubPairing.onQrScanResult(result.contents)\n"
            "    }\n\n"
            "    override fun onNewIntent(intent: Intent) {\n"
            "        super.onNewIntent(intent)\n"
            "        setIntent(intent)\n"
            "        org.yuzu.yuzu_emu.savehub.SaveHubPairing.handlePairingIntent(this, intent)\n"
            "    }\n"
        )
        text = text[:end_idx] + addition + text[end_idx:]
        print("  [ok]   patched: MainActivity saveHubQrScanner + onNewIntent")
    else:
        print("  [skip] already patched: MainActivity saveHubQrScanner + onNewIntent")

    ma.write_text(text, encoding="utf-8")


def patch_coexist_package(eden_root: pathlib.Path) -> None:
    gradle = eden_root / "src" / "android" / "app" / "build.gradle.kts"
    text = gradle.read_text(encoding="utf-8")

    text = replace_once(
        text,
        '        applicationId = "dev.eden.eden_emulator"',
        '        applicationId = "dev.eden.eden_emulator.savehub"',
        "build.gradle.kts coexist applicationId",
    )
    text = replace_once(
        text,
        '            manifestPlaceholders += mapOf("appNameBase" to "Eden")',
        '            manifestPlaceholders += mapOf("appNameBase" to "Eden SaveHub")',
        "build.gradle.kts coexist appNameBase",
    )
    if 'applicationId = "dev.legacy.eden_emulator"' in text:
        text = replace_once(
            text,
            '            applicationId = "dev.legacy.eden_emulator"',
            '            applicationId = "dev.legacy.eden_emulator.savehub"',
            "build.gradle.kts coexist legacy applicationId",
        )
    if 'resValue("string", "app_name", "Eden$suffix")' in text:
        text = replace_once(
            text,
            '        resValue("string", "app_name", "Eden$suffix")',
            '        resValue("string", "app_name", "Eden SaveHub$suffix")',
            "build.gradle.kts coexist app_name",
        )
    gradle.write_text(text, encoding="utf-8")


def main() -> int:
    parser = argparse.ArgumentParser(description="Inject SaveHub LAN sync into Eden Android")
    parser.add_argument("--eden-dir", required=True, help="Path to upstream Eden checkout")
    parser.add_argument(
        "--default-server-url",
        default="http://192.168.0.101:8765",
        help="Default primary LAN SaveHub PC server URL baked into prefs",
    )
    parser.add_argument(
        "--default-fallback-url",
        default="",
        help="Optional default fallback (e.g. Tailscale) SaveHub PC server URL baked into prefs",
    )
    parser.add_argument(
        "--coexist",
        action="store_true",
        help="Use applicationId dev.eden.eden_emulator.savehub ('Eden SaveHub') to coexist with official Eden",
    )
    args = parser.parse_args()

    overlay_root = pathlib.Path(__file__).resolve().parent
    eden_root = pathlib.Path(args.eden_dir).resolve()
    if not (eden_root / "src" / "android").is_dir():
        print(f"ERROR: {eden_root} does not look like an Eden repository", file=sys.stderr)
        return 1

    print(f"Applying SaveHub LAN overlay to {eden_root}...")
    copy_kotlin_sources(overlay_root, eden_root, args.default_server_url, args.default_fallback_url)
    patch_gradle_dependencies(eden_root)
    patch_proguard(eden_root)
    patch_manifest(eden_root)
    patch_strings(eden_root)
    patch_emulation_fragment(eden_root)
    patch_home_settings(eden_root)
    patch_main_activity(eden_root)
    if args.coexist:
        patch_coexist_package(eden_root)
    print("SaveHub LAN overlay applied successfully!")
    return 0


if __name__ == "__main__":
    sys.exit(main())

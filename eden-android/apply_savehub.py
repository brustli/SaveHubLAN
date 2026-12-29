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


def patch_manifest(eden_root: pathlib.Path) -> None:
    manifest = eden_root / "src" / "android" / "app" / "src" / "main" / "AndroidManifest.xml"
    text = manifest.read_text(encoding="utf-8")
    if 'android:usesCleartextTraffic="true"' in text:
        print("  [skip] AndroidManifest.xml already enables usesCleartextTraffic")
        return
    updated = replace_once(
        text,
        'android:name="org.yuzu.yuzu_emu.YuzuApplication"',
        'android:name="org.yuzu.yuzu_emu.YuzuApplication"\n        android:usesCleartextTraffic="true"',
        "AndroidManifest.xml usesCleartextTraffic",
    )
    manifest.write_text(updated, encoding="utf-8")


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
    anchor = "        super.onResume()\n        applyFullscreenPreference()"
    replacement = (
        "        super.onResume()\n"
        "        applyFullscreenPreference()\n"
        "        org.yuzu.yuzu_emu.savehub.SaveHubSyncManager.syncOnAppForegroundAsync()"
    )
    text = replace_once(text, anchor, replacement, "MainActivity onResume foreground auto-sync")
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

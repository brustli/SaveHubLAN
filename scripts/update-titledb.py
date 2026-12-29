#!/usr/bin/env python3
"""
Builds a comprehensive, clean Switch TitleID -> {cn, en} mapping table from
community Blawar TitleDB feeds (CN, HK, US, GB, JP) plus hand-curated
Simplified Chinese overrides and cross-region Chinese name propagation.

Outputs:
  internal/titledb/bundled_titledb.json  (sorted, compact, UTF-8 JSON for GitHub & go:embed)
"""

import argparse
import json
import pathlib
import re
import sys
import urllib.request

TITLE_ID_RE = re.compile(r"^[0-9A-F]{16}$")

FEEDS = {
    "cn": "https://raw.githubusercontent.com/blawar/titledb/master/CN.zh.json",
    "hk": "https://raw.githubusercontent.com/blawar/titledb/master/HK.zh.json",
    "us": "https://raw.githubusercontent.com/blawar/titledb/master/US.en.json",
    "gb": "https://raw.githubusercontent.com/blawar/titledb/master/GB.en.json",
    "jp": "https://raw.githubusercontent.com/blawar/titledb/master/JP.ja.json",
}

WHITESPACE_RE = re.compile(r"\s+")
TRADEMARK_RE = re.compile(r"[™®©]")
NON_ALNUM_RE = re.compile(r"[^a-z0-9]+")


def clean_name(raw: str) -> str:
    if not raw:
        return ""
    s = TRADEMARK_RE.sub("", str(raw))
    s = WHITESPACE_RE.sub(" ", s).strip()
    return s


def norm_en_key(en: str) -> str:
    k = NON_ALNUM_RE.sub(" ", clean_name(en).lower()).strip()
    return k


def is_base_game_tid(tid: str) -> bool:
    if not TITLE_ID_RE.match(tid):
        return False
    # Switch save directories are keyed by base application TitleIDs (low 12 bits == 0x000).
    # Exclude updates (...800) and DLC (...001..7FF / ...801..FFF) to keep the map lean & accurate.
    return tid.endswith("000")


def fetch_json(url: str, cache_dir: pathlib.Path, key: str) -> dict:
    cache_path = cache_dir / f"{key}.json"
    if cache_path.exists() and cache_path.stat().st_size > 100:
        print(f"  [cache] {key} <- {cache_path}")
        return json.loads(cache_path.read_text(encoding="utf-8"))
    print(f"  [fetch] {key} <- {url}")
    req = urllib.request.Request(url, headers={"User-Agent": "SaveHubLAN-TitleDB-Updater/1.0"})
    try:
        with urllib.request.urlopen(req, timeout=60) as resp:
            raw = resp.read()
    except Exception as e:
        print(f"  [warn]  failed to fetch {key} ({url}): {e}", file=sys.stderr)
        return {}
    cache_dir.mkdir(parents=True, exist_ok=True)
    cache_path.write_bytes(raw)
    return json.loads(raw.decode("utf-8"))


def extract_names(raw_feed: dict) -> dict[str, str]:
    out: dict[str, str] = {}
    if not isinstance(raw_feed, dict):
        return out
    for k, item in raw_feed.items():
        if not isinstance(item, dict):
            continue
        tid = str(item.get("id") or k or "").strip().upper()
        if not is_base_game_tid(tid):
            continue
        name = clean_name(item.get("name") or "")
        if not name:
            continue
        if tid not in out:
            out[tid] = name
    return out


def has_cjk(text: str) -> bool:
    for ch in text:
        if "\u4e00" <= ch <= "\u9fff" or "\u3400" <= ch <= "\u4dbf":
            return True
    return False


def main() -> int:
    parser = argparse.ArgumentParser(description="Build comprehensive Switch TitleDB JSON")
    parser.add_argument(
        "--cache-dir",
        default="titledb_cache",
        help="Directory for caching raw Blawar feed downloads",
    )
    parser.add_argument(
        "--overrides",
        default="internal/titledb/cn_overrides.json",
        help="Optional curated Simplified Chinese overrides JSON",
    )
    parser.add_argument(
        "--output",
        default="internal/titledb/bundled_titledb.json",
        help="Destination path for merged compact TitleDB JSON",
    )
    args = parser.parse_args()

    cache_dir = pathlib.Path(args.cache_dir)
    feeds_data: dict[str, dict[str, str]] = {}
    for key, url in FEEDS.items():
        raw = fetch_json(url, cache_dir, key)
        parsed = extract_names(raw)
        feeds_data[key] = parsed
        print(f"  [parse] {key}: {len(parsed)} base game TitleIDs")

    all_tids: set[str] = set()
    for d in feeds_data.values():
        all_tids.update(d.keys())

    overrides_path = pathlib.Path(args.overrides)
    overrides: dict[str, dict] = {}
    if overrides_path.exists():
        overrides = json.loads(overrides_path.read_text(encoding="utf-8"))
        for tid in list(overrides.keys()):
            norm = tid.strip().upper()
            if TITLE_ID_RE.match(norm):
                all_tids.add(norm)

    # First pass: direct per-TitleID resolution across regions + curated overrides.
    prelim: dict[str, dict[str, str]] = {}
    en_to_cn: dict[str, str] = {}

    for tid in sorted(all_tids):
        cn = ""
        for region in ("cn", "hk"):
            cand = feeds_data.get(region, {}).get(tid, "")
            if cand and has_cjk(cand):
                cn = cand
                break

        en = ""
        for region in ("us", "gb", "hk", "jp"):
            cand = feeds_data.get(region, {}).get(tid, "")
            if cand:
                en = cand
                break

        ov = overrides.get(tid)
        is_override = False
        if isinstance(ov, dict):
            if ov.get("cn"):
                cn = clean_name(ov["cn"])
                is_override = True
            if ov.get("en"):
                en = clean_name(ov["en"])

        if cn or en:
            prelim[tid] = {"cn": cn, "en": en}
            if cn and en:
                ek = norm_en_key(en)
                # Require reasonably specific English name (>= 4 chars) before propagating cross-region.
                if len(ek) >= 4 and (is_override or ek not in en_to_cn):
                    en_to_cn[ek] = cn

    # Second pass: cross-region Chinese propagation (e.g. US/EU ROM variant inherits HK/CN name).
    merged: dict[str, dict[str, str]] = {}
    cn_count = 0
    propagated = 0
    en_count = 0

    for tid in sorted(prelim.keys()):
        cn = prelim[tid]["cn"]
        en = prelim[tid]["en"]
        if not cn and en:
            ek = norm_en_key(en)
            if ek in en_to_cn:
                cn = en_to_cn[ek]
                propagated += 1

        entry: dict[str, str] = {}
        if cn:
            entry["cn"] = cn
            cn_count += 1
        if en and en != cn:
            entry["en"] = en
            en_count += 1
        elif en and not cn:
            entry["en"] = en
            en_count += 1

        if entry:
            merged[tid] = entry

    out_path = pathlib.Path(args.output)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    lines = ["{"]
    tids_sorted = sorted(merged.keys())
    for idx, tid in enumerate(tids_sorted):
        comma = "," if idx < len(tids_sorted) - 1 else ""
        val = json.dumps(merged[tid], ensure_ascii=False, separators=(",", ":"))
        lines.append(f'  "{tid}":{val}{comma}')
    lines.append("}\n")
    out_path.write_text("\n".join(lines), encoding="utf-8")

    size_kb = out_path.stat().st_size / 1024
    print(
        f"\nDone! Wrote {len(merged)} Switch base games "
        f"(Chinese: {cn_count}, incl. {propagated} cross-region propagated; EN/Intl: {en_count}) "
        f"-> {out_path} ({size_kb:.1f} KiB)"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())

#!/usr/bin/env python3
"""Build Synology DSM 7 Package Source JSON catalogs and landing page from SPK files."""

from __future__ import annotations

import argparse
import hashlib
from html import escape
import json
from pathlib import Path
import re
import shutil
from string import Template
import tarfile

ARCHES = {
    "x86_64": ("apollolake", "Intel / AMD (Plus, xs, RS, VirtualDSM)"),
    "aarch64": ("armada37xx", "ARM64 (ARMv8: rtd1296, rtd1619, rtd1619b, armada37xx)"),
}

VERSION_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9]+)?$")
REPO_RE = re.compile(r"^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$")

LANDING_TEMPLATE = Template(
    """<!DOCTYPE html>
<html lang="en" dir="ltr">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <meta name="color-scheme" content="light dark">
  <title>Active SQL Backup — Synology DSM 7 Package Source</title>
  <link rel="icon" type="image/png" href="icon-72.png">
  <style>
    :root {
      --bg: #f4f6f9;
      --panel: #ffffff;
      --text: #161c24;
      --muted: #5b6675;
      --border: #d8dee6;
      --brand: #0066cc;
      --brand-soft: #e8f2fc;
      --ok: #137333;
      --err: #b3261e;
    }
    @media (prefers-color-scheme: dark) {
      :root {
        --bg: #11151b;
        --panel: #181e26;
        --text: #e6edf3;
        --muted: #9aa6b5;
        --border: #2c3542;
        --brand: #4ea1ff;
        --brand-soft: #13283f;
        --ok: #6dd58c;
        --err: #f2b8b5;
      }
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      font-family: system-ui, -apple-system, "Segoe UI", Tahoma, Arial, sans-serif;
      background: var(--bg);
      color: var(--text);
      line-height: 1.6;
    }
    main {
      max-inline-size: 860px;
      margin: 0 auto;
      padding: 32px 20px 56px;
      display: grid;
      gap: 20px;
    }
    .hero {
      display: flex;
      align-items: center;
      gap: 16px;
      flex-wrap: wrap;
    }
    .hero img {
      inline-size: 64px;
      block-size: 64px;
      border-radius: 14px;
    }
    h1 { margin: 0; font-size: 1.5rem; }
    h2 { margin: 0 0 8px; font-size: 1.125rem; }
    .subtitle { margin: 4px 0 0; color: var(--muted); font-size: 0.95rem; }
    .badge {
      display: inline-block;
      padding: 3px 10px;
      border-radius: 999px;
      background: var(--brand-soft);
      color: var(--brand);
      font-weight: 700;
      font-size: 0.85rem;
      direction: ltr;
    }
    .card {
      background: var(--panel);
      border: 1px solid var(--border);
      border-radius: 10px;
      padding: 20px;
      display: grid;
      gap: 14px;
    }
    .source-block {
      display: grid;
      gap: 6px;
      padding: 12px;
      border: 1px solid var(--border);
      border-radius: 8px;
    }
    .source-head {
      display: flex;
      justify-content: space-between;
      align-items: center;
      gap: 8px;
      flex-wrap: wrap;
    }
    .copy-row {
      display: flex;
      gap: 8px;
      align-items: center;
      flex-wrap: wrap;
    }
    input[type="url"] {
      flex: 1 1 300px;
      min-block-size: 38px;
      padding: 6px 10px;
      border: 1px solid var(--border);
      border-radius: 6px;
      background: var(--bg);
      color: var(--text);
      font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
      font-size: 0.84rem;
      direction: ltr;
    }
    .copy-wrap {
      position: relative;
      display: inline-flex;
      align-items: center;
      gap: 8px;
    }
    .btn {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      min-block-size: 38px;
      padding: 6px 14px;
      border-radius: 6px;
      border: 1px solid var(--border);
      background: var(--panel);
      color: var(--text);
      font-weight: 600;
      font-size: 0.88rem;
      text-decoration: none;
      cursor: pointer;
    }
    .btn-primary {
      background: var(--brand);
      border-color: var(--brand);
      color: #fff;
    }
    .copy-tip {
      font-size: 0.82rem;
      font-weight: 600;
      color: var(--ok);
      opacity: 0;
      transition: opacity 0.2s ease;
      pointer-events: none;
    }
    .copy-button[data-copied] + .copy-tip,
    .copy-button[data-failed] + .copy-tip {
      opacity: 1;
    }
    .copy-button[data-failed] + .copy-tip {
      color: var(--err);
    }
    ol { margin: 0; padding-inline-start: 22px; display: grid; gap: 6px; }
    code {
      direction: ltr;
      unicode-bidi: isolate;
      font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
      font-size: 0.86em;
      padding: 1px 5px;
      border-radius: 4px;
      background: var(--bg);
      border: 1px solid var(--border);
    }
    .links { display: flex; gap: 10px; flex-wrap: wrap; }
    .meta { color: var(--muted); font-size: 0.85rem; margin: 0; }
    @media (prefers-reduced-motion: reduce) {
      .copy-tip { transition: none; }
    }
  </style>
</head>
<body>
  <main>
    <header class="hero">
      <img src="icon-256.png" alt="Active SQL Backup icon">
      <div>
        <h1>Active SQL Backup <span class="badge">v$version</span></h1>
        <p class="subtitle">Official Synology DSM 7 Package Source — Automatic updates directly inside Package Center</p>
      </div>
    </header>

    <section class="card">
      <h2>Package Source URLs</h2>
      <p class="meta">Copy the URL matching your Synology CPU architecture and add it in <strong>Package Center → Settings → Package Sources</strong> to receive updates automatically.</p>

      <div class="source-block">
        <div class="source-head">
          <label for="src-x86"><strong>Intel / AMD (x86_64)</strong></label>
          <span class="meta">Plus, xs, RS, VirtualDSM</span>
        </div>
        <div class="copy-row">
          <input id="src-x86" type="url" readonly value="$x86_url" spellcheck="false">
          <span class="copy-wrap">
            <button type="button" class="btn copy-button" data-target="src-x86">Copy URL</button>
            <span class="copy-tip" role="status"></span>
          </span>
        </div>
      </div>

      <div class="source-block">
        <div class="source-head">
          <label for="src-arm"><strong>ARM64 (aarch64 / armv8)</strong></label>
          <span class="meta">Value, j, rtd1296, rtd1619, rtd1619b, armada37xx</span>
        </div>
        <div class="copy-row">
          <input id="src-arm" type="url" readonly value="$arm_url" spellcheck="false">
          <span class="copy-wrap">
            <button type="button" class="btn copy-button" data-target="src-arm">Copy URL</button>
            <span class="copy-tip" role="status"></span>
          </span>
        </div>
      </div>
    </section>

    <section class="card">
      <h2>Setup in Synology DSM 7</h2>
      <ol>
        <li>Open <strong>Package Center</strong> → <strong>Settings</strong> → <strong>General</strong> → select <strong>Any publisher</strong>.</li>
        <li>Open the <strong>Package Sources</strong> tab and click <strong>Add</strong>.</li>
        <li>Enter <code>Active SQL Backup</code> as the Name, paste the URL for your NAS architecture above, and click <strong>OK</strong>.</li>
        <li>Open the <strong>Community</strong> tab to install the app. Future releases will display the native <strong>Update</strong> button inside Package Center.</li>
      </ol>
      <p class="meta">Check your NAS CPU family via SSH: <code>synogetkeyvalue /etc.defaults/synoinfo.conf unique</code></p>
      <div class="links">
        <a class="btn btn-primary" href="$x86_link">Download SPK (x86_64)</a>
        <a class="btn" href="$arm_link">Download SPK (aarch64)</a>
        <a class="btn" href="$release_url">GitHub Release</a>
        <a class="btn" href="$repo_url">Source Code</a>
      </div>
    </section>

    <section class="card" dir="rtl" lang="ar">
      <h2>الشرح وخطوات التفعيل بالعربية</h2>
      <p class="meta">مستودع حزم Synology DSM 7 الرسمي لتطبيق <strong>Active SQL Backup</strong> — انسخ الرابط المناسب لمعالج جهازك من الأعلى وأضفه مرة واحدة لتصلك التحديثات تلقائياً داخل Package Center.</p>
      <ol>
        <li>افتح <strong>Package Center</strong> ← <strong>Settings</strong> ← <strong>General</strong> ← اختر <strong>Any publisher</strong>.</li>
        <li>انتقل إلى تبويب <strong>Package Sources</strong> واضغط <strong>Add</strong>.</li>
        <li>اكتب الاسم <code>Active SQL Backup</code> والصق الرابط المناسب لمعالج جهازك ثم اضغط <strong>OK</strong>.</li>
        <li>افتح تبويب <strong>Community</strong> لتثبيت التطبيق، وبعد ذلك ستظهر لك إشعارات التحديث وزر <strong>Update</strong> تلقائياً داخل Package Center.</li>
      </ol>
      <p class="meta">لمعرفة نوع معالج جهازك عبر SSH: <code>synogetkeyvalue /etc.defaults/synoinfo.conf unique</code></p>
    </section>
  </main>
  <script>
    function legacyCopy(text) {
      const prev = document.activeElement;
      const ta = Object.assign(document.createElement("textarea"), { value: text });
      ta.setAttribute("readonly", "");
      ta.style.cssText = "position:fixed;inset-block-start:0;opacity:0";
      document.body.append(ta);
      ta.select();
      try { return document.execCommand("copy"); }
      finally { ta.remove(); prev?.focus({ preventScroll: true }); }
    }
    const timers = new WeakMap();
    let lastMsg = "";
    document.querySelectorAll(".copy-button").forEach((btn) => {
      btn.addEventListener("click", async () => {
        const input = document.getElementById(btn.dataset.target);
        const tip = btn.nextElementSibling;
        if (!input || !tip) return;
        let ok = false;
        try {
          await navigator.clipboard.writeText(input.value);
          ok = true;
        } catch {
          ok = legacyCopy(input.value);
        }
        clearTimeout(timers.get(btn));
        btn.removeAttribute("data-copied");
        btn.removeAttribute("data-failed");
        let msg = ok ? "Copied ✓" : "Copy failed";
        if (msg === lastMsg) msg += "\\u00A0";
        lastMsg = msg;
        tip.textContent = "";
        btn.setAttribute(ok ? "data-copied" : "data-failed", "");
        requestAnimationFrame(() => { tip.textContent = msg; });
        timers.set(btn, setTimeout(() => {
          btn.removeAttribute("data-copied");
          btn.removeAttribute("data-failed");
          tip.textContent = "";
        }, 2000));
      });
    });
  </script>
</body>
</html>
"""
)


def parse_info(spk_path: Path, expected_version: str, expected_token: str) -> dict[str, str]:
    with tarfile.open(spk_path, mode="r:*") as archive:
        member = archive.getmember("INFO")
        stream = archive.extractfile(member)
        if stream is None:
            raise ValueError(f"{spk_path.name}: INFO entry is not a regular file")
        raw = stream.read().decode("utf-8")
    info = dict(re.findall(r'^([a-z_]+)="([^"\n]*)"$', raw, re.M))
    if info.get("package") != "synosqlbackup":
        raise ValueError(f"{spk_path.name}: unexpected package={info.get('package')!r}")
    if info.get("version") != expected_version:
        raise ValueError(
            f"{spk_path.name}: INFO version={info.get('version')!r} != {expected_version!r}"
        )
    arch_tokens = set(info.get("arch", "").split())
    if expected_token not in arch_tokens:
        raise ValueError(
            f"{spk_path.name}: missing expected arch token {expected_token!r} in {info.get('arch')!r}"
        )
    return info


def default_tag(version: str) -> str:
    return f"v{version.split('-', 1)[0]}"


def build_catalog(
    *,
    version: str,
    repo: str,
    base_url: str,
    dist_dir: Path,
    output_dir: Path,
    tag: str | None = None,
    changelog: str = "",
    icon_72: Path | None = None,
    icon_256: Path | None = None,
) -> dict[str, dict]:
    if not VERSION_RE.match(version):
        raise ValueError(f"invalid version {version!r} (expected X.Y.Z or X.Y.Z-NNNN)")
    if not REPO_RE.match(repo):
        raise ValueError(f"invalid repository {repo!r} (expected owner/repo)")

    release_tag = tag.strip() if tag and tag.strip() else default_tag(version)
    clean_base = base_url.rstrip("/")
    repo_root = Path(__file__).resolve().parents[1]
    icon_72_src = icon_72 or (repo_root / "spk" / "PACKAGE_ICON.PNG")
    icon_256_src = icon_256 or (repo_root / "spk" / "PACKAGE_ICON_256.PNG")

    catalogs: dict[str, dict] = {}
    dl_links: dict[str, str] = {}

    # Validate both architecture SPKs before writing anything to output_dir.
    for arch_key, (required_token, _) in ARCHES.items():
        spk_name = f"SynoSQLBackup_{arch_key}_{version}.spk"
        spk_path = dist_dir / spk_name
        if not spk_path.is_file():
            raise FileNotFoundError(f"missing SPK artifact: {spk_path}")
        info = parse_info(spk_path, version, required_token)
        data = spk_path.read_bytes()

        desc_ara = info.get("description_ara", "").strip()
        desc_en = info.get("description", "").strip()
        desc = f"{desc_en} — {desc_ara}" if desc_en and desc_ara else (desc_en or desc_ara)

        link = f"https://github.com/{repo}/releases/download/{release_tag}/{spk_name}"
        dl_links[arch_key] = link

        maintainer_url = info.get("maintainer_url") or f"https://github.com/{repo}"
        distributor_url = info.get("distributor_url") or maintainer_url
        support_url = info.get("support_url") or f"https://github.com/{repo}/issues"

        entry = {
            "package": "synosqlbackup",
            "version": info["version"],
            "dname": info.get("displayname") or "Active SQL Backup",
            "desc": desc,
            "changelog": changelog.strip() or f"Release {release_tag} ({version})",
            "maintainer": info.get("maintainer") or "Active SQL Backup",
            "maintainer_url": maintainer_url,
            "distributor": info.get("distributor") or "Active SQL Backup",
            "distributor_url": distributor_url,
            "support_url": support_url,
            "link": link,
            "thumbnail": [f"{clean_base}/icon-72.png", f"{clean_base}/icon-256.png"],
            "thumbnail_retina": [f"{clean_base}/icon-256.png", f"{clean_base}/icon-256.png"],
            "snapshot": [],
            "md5": hashlib.md5(data).hexdigest(),
            "sha256": hashlib.sha256(data).hexdigest(),
            "size": len(data),
            "qinst": False,
            "qupgrade": True,
            "qstart": False,
            "startable": "yes",
            "deppkgs": None,
            "conflictpkgs": None,
            "thirdparty": True,
            "beta": False,
        }
        catalogs[arch_key] = {"packages": [entry]}

    output_dir.mkdir(parents=True, exist_ok=True)
    for arch_key, catalog in catalogs.items():
        arch_dir = output_dir / arch_key
        arch_dir.mkdir(parents=True, exist_ok=True)
        (arch_dir / "index.json").write_text(
            json.dumps(catalog, ensure_ascii=False, indent=2) + "\n",
            encoding="utf-8",
        )

    shutil.copyfile(icon_72_src, output_dir / "icon-72.png")
    shutil.copyfile(icon_256_src, output_dir / "icon-256.png")
    (output_dir / ".nojekyll").write_text("", encoding="utf-8")

    html = LANDING_TEMPLATE.substitute(
        {
            k: escape(v, quote=True)
            for k, v in {
                "version": version,
                "x86_url": f"{clean_base}/x86_64/index.json",
                "arm_url": f"{clean_base}/aarch64/index.json",
                "x86_link": dl_links["x86_64"],
                "arm_link": dl_links["aarch64"],
                "release_url": f"https://github.com/{repo}/releases/tag/{release_tag}",
                "repo_url": f"https://github.com/{repo}",
            }.items()
        }
    )
    (output_dir / "index.html").write_text(html, encoding="utf-8")
    return catalogs


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True, help="SPK version (e.g. 1.5.0-0001)")
    parser.add_argument("--tag", default="", help="GitHub release tag (defaults to vX.Y.Z)")
    parser.add_argument(
        "--repo",
        default="MohammedXAbdo/synology-sql-backup",
        help="GitHub repository (owner/repo)",
    )
    parser.add_argument(
        "--base-url",
        required=True,
        help="GitHub Pages base URL (e.g. https://mohammedxabdo.github.io/synology-sql-backup)",
    )
    parser.add_argument("--dist", type=Path, default=Path("dist"), help="Directory containing .spk files")
    parser.add_argument("--changelog", default="", help="Release changelog summary")
    parser.add_argument("--output", type=Path, default=Path("_site"), help="Output directory for Pages site")
    args = parser.parse_args()

    build_catalog(
        version=args.version,
        repo=args.repo,
        base_url=args.base_url,
        dist_dir=args.dist,
        output_dir=args.output,
        tag=args.tag or None,
        changelog=args.changelog,
    )


if __name__ == "__main__":
    main()

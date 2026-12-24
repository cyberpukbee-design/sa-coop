#!/usr/bin/env python3
"""Builds the mod and SA-PHONE.exe and packs dist/SA-PHONE.zip, unpacked over the game's folder.

    python tools/phone_package.py FFMPEG_DIR     an unpacked Windows build of ffmpeg: bin/ffmpeg.exe and LICENSE.txt
"""
import json
import os
import subprocess
import sys
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


def go_licenses():
    """The notices of the Go modules inside SA-PHONE.exe."""
    env = dict(os.environ, GOOS="windows", GOARCH="amd64")
    out = subprocess.run(["go", "list", "-deps", "-json=Module", "."], cwd=ROOT / "phone", env=env, check=True, capture_output=True,
                         text=True).stdout
    mods, at, dec = {}, 0, json.JSONDecoder()
    while at < len(out):
        obj, at = dec.raw_decode(out, at)
        while at < len(out) and out[at].isspace():
            at += 1
        m = obj.get("Module")
        if m and not m.get("Main"):
            mods[m["Path"]] = Path(m["Dir"])
    text = []
    for name, d in sorted(mods.items()):
        files = [f for f in d.iterdir() if f.is_file() and f.name.upper().startswith(("LICENSE", "COPYING"))]
        if not files:
            sys.exit(f"no license file in {name}")
        text += [f"==== {name} ====\n" + f.read_text(encoding="utf-8") for f in files]
    goroot = subprocess.run(["go", "env", "GOROOT"], check=True, capture_output=True, text=True).stdout.strip()
    return "\n\n".join(text + ["==== Go ====\n" + (Path(goroot) / "LICENSE").read_text(encoding="utf-8")])


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    ff = Path(sys.argv[1])
    subprocess.run([sys.executable, str(ROOT / "tools" / "build.py"), "client", "server", "loader"], check=True)
    dist = ROOT / "dist"
    dist.mkdir(exist_ok=True)
    exe = dist / "SA-PHONE.exe"
    subprocess.run(["go", "build", "-trimpath", "-ldflags=-s -w", "-o", str(exe), "."], cwd=ROOT / "phone", check=True,
                   env=dict(os.environ, GOOS="windows", GOARCH="amd64", CGO_ENABLED="0"))
    out, tp = ROOT / "build" / "release" / "bin", ROOT / "third_party"
    files = {
        "SA-PHONE.exe": exe,
        "coop.asi": out / "coop.dll",
        "coop/coop-server.exe": out / "coop-server.exe",
        "coop/loader/vorbisFile.dll": out / "vorbisFile.dll",
        "coop/phone/ffmpeg.exe": ff / "bin" / "ffmpeg.exe",
        "coop/licenses/FFmpeg.txt": ff / "LICENSE.txt",
        "coop/licenses/SA-COOP.txt": ROOT / "LICENSE",
        "coop/licenses/ENet.txt": tp / "enet" / "LICENSE",
        "coop/licenses/MinHook.txt": tp / "minhook" / "LICENSE.txt",
        "coop/licenses/FontAwesome.txt": tp / "fontawesome" / "LICENSE.txt",
        "coop/licenses/ZeroTier.txt": tp / "zerotier" / "LICENSE-MPL.txt",
        "coop/licenses/prometheus-cpp-lite.txt": tp / "zerotier" / "ext" / "prometheus-cpp-lite-1.0" / "LICENSE",
        "coop/licenses/nlohmann-json.txt": tp / "zerotier" / "ext" / "nlohmann" / "LICENSE.MIT",
    }
    with zipfile.ZipFile(dist / "SA-PHONE.zip", "w", zipfile.ZIP_DEFLATED) as z:
        for name, f in files.items():
            z.write(f, name)
        z.writestr("Как играть с телефоном.txt", "\ufeff" + (ROOT / "phone" / "README.ru.md").read_text(encoding="utf-8").split("## Сборка")[0])
        z.writestr("coop/licenses/SA-PHONE-libraries.txt", go_licenses())
        z.writestr("coop/licenses/Sources.txt",
                   "ffmpeg.exe: FFmpeg with x264, GPL 3. A build of https://github.com/BtbN/FFmpeg-Builds; its source: https://ffmpeg.org\n"
                   "ZeroTier One 1.16.2: third_party/zerotier of https://github.com/Karimov-Akbar/sa-coop\n"
                   "SA:COOP, changed for the phone's player: https://github.com/Karimov-Akbar/sa-coop\n")
    print(dist / "SA-PHONE.zip")


if __name__ == "__main__":
    main()

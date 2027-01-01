#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Packs the phone for the TP-Link NX620v (Linux ARM64): mdd-phone, the four programs in one file.

The same commit and binaries always give the same bytes. The package carries the licenses of
everything linked into the programs and says where the exact source is.

usage: package-nx620v.py VERSION BIN_DIR CODEC_SRC_DIR GO OUTPUT_DIR
BIN_DIR holds mdd-phone. CODEC_SRC_DIR holds the unpacked opencore-amr-* and vo-amrwbenc-* sources. GOMODCACHE must be set.
"""
import glob
import gzip
import hashlib
import io
import os
import re
import struct
import subprocess
import sys
import tarfile

PROGRAM = "mdd-phone"
CODECS = "AMR codecs: opencore-amr 0.1.6 and vo-amrwbenc 0.1.3, from https://sourceforge.net/projects/opencore-amr/\n"
REPOSITORY = "https://github.com/diogosilvan/router-phone"
LICENSE = re.compile(r"^(licen[cs]e|copying|notice|patents)([._-].*)?$", re.I)


def read(path):
    with open(path, "rb") as f:
        return f.read()


def license_files(folder):
    return [os.path.join(folder, n) for n in sorted(os.listdir(folder)) if LICENSE.match(n)]


def module_dir(cache, path, version):
    escaped = re.sub(r"[A-Z]", lambda m: "!" + m[0].lower(), path)
    return os.path.join(cache, *f"{escaped}@{version}".split("/"))


def strip(data):
    """Drops the sections the loader ignores, such as debug data with the folders of whoever built it.

    The loaded segments stay as they are, except for the section table fields of the ELF header.
    """
    table, = struct.unpack_from("<Q", data, 32)
    count, = struct.unpack_from("<H", data, 56)
    end = 0
    for i in range(count):
        offset, _, _, size = struct.unpack_from("<QQQQ", data, table + 56 * i + 8)
        end = max(end, offset + size)
    out = bytearray(data[:end])
    struct.pack_into("<Q", out, 40, 0)
    struct.pack_into("<HH", out, 60, 0, 0)
    return bytes(out)


def main():
    if len(sys.argv) != 6:
        sys.exit(__doc__)
    version, bins, codecs, go, folder = sys.argv[1:]
    output = os.path.join(folder, f"nx620v-all-{version}-arm64.tar.gz")
    root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    git = lambda *a: subprocess.run(["git", "-C", root, *a], check=True, capture_output=True, text=True).stdout.strip()
    if git("status", "--porcelain"):
        sys.exit("commit first: the package names the commit it was built from")
    commit, cache = git("rev-parse", "HEAD"), os.environ["GOMODCACHE"]

    files, modules = {}, {}
    data = read(os.path.join(bins, PROGRAM))
    if data[:5] != b"\x7fELF\x02" or struct.unpack("<H", data[18:20])[0] != 183:
        sys.exit(f"{PROGRAM} is not a 64-bit ARM Linux program")
    files[PROGRAM] = (strip(data) if b".debug_info" in data else data, 0o755)
    info = subprocess.run([go, "version", "-m", os.path.join(bins, PROGRAM)], check=True, capture_output=True, text=True).stdout
    go_version = re.search(r": (go\S+)", info)[1]
    for line in info.splitlines():
        f = line.split("\t")
        if len(f) > 3 and f[1] == "dep":
            last = f
            modules[f[2]] = f[3]
        elif len(f) > 3 and f[1] == "=>":  # replaced by a copy inside this repository, or by another module
            modules.pop(last[2])
            if not f[2].startswith("."):
                modules[f[2]] = f[3]

    notices = [("Go standard library " + go_version, license_files(os.path.join(os.environ["GOROOT"])))]
    for path, ver in sorted(modules.items()):
        notices.append((f"{path} {ver}", license_files(module_dir(cache, path, ver))))
    for pattern in ("opencore-amr-*", "vo-amrwbenc-*"):
        source = [d for d in glob.glob(os.path.join(codecs, pattern)) if os.path.isdir(d)][0]
        notices.append((os.path.basename(source), license_files(source)))
    text = io.StringIO()
    for title, paths in notices:
        if not paths:
            sys.exit("no license text found for " + title)
        for p in paths:
            text.write(f"\n===== {title}: {os.path.basename(p)} =====\n\n{read(p).decode('utf8', 'replace').replace(chr(13), '')}\n")
    files["THIRD_PARTY_LICENSES.txt"] = (text.getvalue().encode(), 0o644)
    files["LICENSE-GPL-3.0.txt"] = (read(os.path.join(root, "LICENSE")), 0o644)
    files["LICENSE-AGPL-3.0.txt"] = (read(os.path.join(root, "providers/vowifi-go/upstream/vowifi-go/LICENSE")), 0o644)
    files["NOTICE.txt"] = (read(os.path.join(root, "NOTICE")), 0o644)
    files["SOURCE.txt"] = (f"""SIP extension, VoLTE line and VoWiFi engine for the TP-Link NX620v, version {version}

This program is free software, without any warranty. {PROGRAM} is
under the GNU AGPL 3.0; parts shared with the rest of the project are under the GNU GPL 3.0.

Complete source of this version: {REPOSITORY}/tree/{commit}
{CODECS}Built with {go_version} and CGO_ENABLED=1.

If you change this program and let others use it over a network, the AGPL requires you to
offer them the source of your version.
""".encode(), 0o644)

    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w", format=tarfile.USTAR_FORMAT) as tar:
        for name, (data, mode) in sorted(files.items()):
            entry = tarfile.TarInfo(name)
            entry.size, entry.mode = len(data), mode
            tar.addfile(entry, io.BytesIO(data))
    packed = gzip.compress(raw.getvalue(), 9, mtime=0)
    with open(output, "wb") as f:
        f.write(packed)
    print(f"{hashlib.sha256(packed).hexdigest()}  {os.path.basename(output)}  {len(packed)} bytes, {len(modules)} Go modules")


if __name__ == "__main__":
    main()

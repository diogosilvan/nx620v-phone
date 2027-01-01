#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Builds the AMR codecs as static ARM64 libraries for mdd-vowifi, without autotools.

usage: build-amr-codecs.py ZIG SOURCE_DIR OUTPUT_DIR
SOURCE_DIR holds the unpacked opencore-amr-0.1.6 and vo-amrwbenc-0.1.3. OUTPUT_DIR gets lib, include
and lib/pkgconfig.
"""
import os
import re
import shutil
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor

# Plain ARMv8.0: the Cortex-A53 of the GX3000 has no instructions of 8.2, which the A55 of the NX620v has.
TARGET = ["-target", "aarch64-linux-musl", "-mcpu=generic"]
FLAGS = ["-O2", "-w", "-fno-sanitize=undefined", "-fwrapv", "-fno-strict-aliasing"]
CXX_FLAGS = ["-std=gnu++11", "-fno-exceptions", "-fno-rtti"]


def expand(text, values):
    for _ in range(9):
        text = re.sub(r"\$\((\w+)\)", lambda m: values.get(m[1], m[0]), text)
    return text


def recipe(makefile, top, enabled):
    """Reads the source list and the include flags from a Makefile.am."""
    with open(makefile, encoding="utf8") as f:
        lines = re.sub(r"\\\n", " ", f.read()).split("\n")
    values, include, sources, conditions = {"top_srcdir": top}, "", [], []
    for line in map(str.strip, lines):
        if line.startswith("if "):
            conditions.append(line.split()[1] in enabled)
        elif line == "else":
            conditions[-1] = not conditions[-1]
        elif line == "endif":
            conditions.pop()
        elif all(conditions) and (m := re.match(r"(\w+)\s*\+?=\s*(.*)", line)):
            if m[1].startswith("lib") and m[1].endswith("_la_SOURCES"):
                sources += m[2].split()
            elif m[1] == "AM_CFLAGS":
                include += " " + m[2]
            else:
                values[m[1]] = m[2]
    return [expand(s, values) for s in sources if not s.endswith(".h")], expand(include, values).split()


def main():
    if len(sys.argv) != 4:
        sys.exit(__doc__)
    zig, source, output = sys.argv[1], os.path.abspath(sys.argv[2]), os.path.abspath(sys.argv[3])
    opencore, vo = source + "/opencore-amr-0.1.6", source + "/vo-amrwbenc-0.1.3"
    libraries = {
        "opencore-amrnb": (opencore + "/amrnb", opencore, {"AMRNB_DECODER", "AMRNB_ENCODER"}, ["interf_dec.h", "interf_enc.h"]),
        "opencore-amrwb": (opencore + "/amrwb", opencore, set(), ["dec_if.h", "if_rom.h"]),
        "vo-amrwbenc": (vo, vo, set(), ["enc_if.h"]),
    }
    jobs, objects = [], {}
    os.makedirs(output + "/lib/pkgconfig", exist_ok=True)
    for name, (folder, top, enabled, headers) in libraries.items():
        sources, include = recipe(folder + "/Makefile.am", top, enabled)
        os.makedirs(f"{output}/obj/{name}", exist_ok=True)
        os.makedirs(f"{output}/include/{name}", exist_ok=True)
        for h in headers:
            shutil.copy(f"{folder}/{h}", f"{output}/include/{name}/")
        with open(f"{output}/lib/pkgconfig/{name}.pc", "w", encoding="utf8") as f:
            f.write(f"Name: {name}\nDescription: {name}\nVersion: 0\nCflags: -I{output}/include\nLibs: -L{output}/lib -l{name}\n")
        objects[name] = []
        for s in sources:
            path = s if os.path.exists(s) else f"{folder}/{s}"
            obj = f"{output}/obj/{name}/{os.path.basename(s)}.o"
            cxx = path.endswith("pp")
            objects[name].append(obj)
            jobs.append([zig, "c++" if cxx else "cc", *TARGET, *FLAGS, *(CXX_FLAGS if cxx else []), *include, "-c", path, "-o", obj])

    def run(command):
        r = subprocess.run(command, capture_output=True, text=True)
        return f"{command[-3]}: {r.stderr[-400:]}" if r.returncode else None

    with ThreadPoolExecutor(os.cpu_count()) as pool:
        failed = [e for e in pool.map(run, jobs) if e]
    if failed:
        sys.exit("\n".join(failed[:5]))
    for name, l in objects.items():
        archive, listing = f"{output}/lib/lib{name}.a", f"{output}/obj/{name}.rsp"
        with open(listing, "w", encoding="utf8") as f:
            f.write("\n".join(l))
        if os.path.exists(archive):
            os.remove(archive)
        subprocess.run([zig, "ar", "rcs", archive, "@" + listing], check=True)
        print(name, len(l), "files")


if __name__ == "__main__":
    main()

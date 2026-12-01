"""Throwaway experiment: look for the Limbus CDN token inside files downloaded
from Google Play (APKs, split APKs, OBB files, asset packs).

Usage: python scan.py DIR [KNOWN_TOKEN]
Prints a Markdown report. Not part of the final design.
"""
from __future__ import annotations

import io
import lzma
import re
import struct
import sys
import zipfile
from pathlib import Path

HOST_RE = re.compile(rb"[A-Za-z0-9.-]*limbuscompanycdn\.org[!-~]{0,60}")
HOST16_RE = re.compile("limbuscompanycdn".encode("utf-16-le"))
TOKEN_RE = re.compile(rb"\b([a-z]\d{8}_[A-Za-z0-9_-]{20})\b")
SPLIT_RE = re.compile(r"^(.*)\.split(\d+)$")


def unityfs_payload(data: bytes) -> bytes | None:
    """Return the uncompressed data of a UnityFS file, or None if unreadable."""
    try:
        import lz4.block  # type: ignore
    except ImportError:
        return None
    try:
        pos = 8
        (version,) = struct.unpack_from(">I", data, pos)
        pos += 4
        for _ in range(2):
            pos = data.index(b"\0", pos) + 1
        _size, csize, usize, flags = struct.unpack_from(">qIII", data, pos)
        pos += 20
        if version >= 7:
            pos = (pos + 15) & ~15
        if flags & 0x80:
            info = data[len(data) - csize:]
            body = pos
        else:
            info = data[pos:pos + csize]
            body = pos + csize

        def unpack(raw: bytes, kind: int, out: int) -> bytes:
            if kind == 0:
                return raw
            if kind == 1:
                props, dict_size = raw[0], struct.unpack_from("<I", raw, 1)[0]
                lc, rest = props % 9, props // 9
                filt = {"id": lzma.FILTER_LZMA1, "dict_size": dict_size,
                        "lc": lc, "lp": rest % 5, "pb": rest // 5}
                return lzma.LZMADecompressor(lzma.FORMAT_RAW, filters=[filt]).decompress(raw[5:], out)
            return lz4.block.decompress(raw, uncompressed_size=out)

        info = unpack(info, flags & 0x3F, usize)
        if flags & 0x200:
            body = (body + 15) & ~15
        (count,) = struct.unpack_from(">i", info, 16)
        out = io.BytesIO()
        ipos = 20
        for _ in range(count):
            u, c, f = struct.unpack_from(">IIH", info, ipos)
            ipos += 10
            out.write(unpack(data[body:body + c], f & 0x3F, u))
            body += c
        return out.getvalue()
    except Exception as exc:  # the spike only reports
        print(f"  - UnityFS unreadable: {exc!r}")
        return None


def scan(label: str, data: bytes, hits: dict[str, set[str]], tokens: dict[str, set[str]]) -> None:
    if data[:4] == b"PK\x03\x04" and zipfile.is_zipfile(io.BytesIO(data)):
        scan_zip(label, io.BytesIO(data), hits, tokens)  # an APK inside an XAPK
        return
    blobs = [("", data)]
    if data[:8] == b"UnityFS\0":
        payload = unityfs_payload(data)
        if payload is not None:
            blobs.append((" (UnityFS, uncompressed)", payload))
    for suffix, blob in blobs:
        for m in HOST_RE.finditer(blob):
            text = m.group(0).decode("ascii", "replace")
            hits.setdefault(text, set()).add(label + suffix)
            for t in TOKEN_RE.finditer(m.group(0)):
                tokens.setdefault(t.group(1).decode(), set()).add(label + suffix)
        if HOST16_RE.search(blob):
            hits.setdefault("<UTF-16 limbuscompanycdn>", set()).add(label + suffix)


def scan_zip(rel: str, source, hits: dict[str, set[str]], tokens: dict[str, set[str]]) -> None:
    with zipfile.ZipFile(source) as z:
        infos = z.infolist()
        print(f"\n### Inside `{rel}` ({len(infos)} entries)\n")
        shown = sorted(infos, key=lambda i: -i.file_size)[:25]
        for i in shown:
            print(f"- `{i.filename}` {i.file_size:,} bytes ({i.compress_size:,} stored)")
        data_entries = [i for i in infos if "bin/Data/" in i.filename and i not in shown]
        if data_entries:
            print(f"- … and {len(data_entries)} more under bin/Data, e.g. " +
                  ", ".join(f"`{i.filename}`" for i in data_entries[:15]))
        groups: dict[str, list[tuple[int, zipfile.ZipInfo]]] = {}
        for i in infos:
            m = SPLIT_RE.match(i.filename)
            if m:
                groups.setdefault(m.group(1), []).append((int(m.group(2)), i))
        grouped = {id(i) for parts in groups.values() for _, i in parts}
        for i in infos:
            if id(i) in grouped or i.is_dir():
                continue
            parts = groups.get(i.filename)
            data = z.read(i)
            if parts:
                data += b"".join(z.read(pi) for _, pi in sorted(parts, key=lambda x: x[0]))
            scan(f"{rel}!{i.filename}", data, hits, tokens)
        for base, parts in groups.items():
            if base not in z.namelist():
                data = b"".join(z.read(pi) for _, pi in sorted(parts, key=lambda x: x[0]))
                scan(f"{rel}!{base}.split*", data, hits, tokens)


def main() -> None:
    root = Path(sys.argv[1])
    known = sys.argv[2] if len(sys.argv) > 2 else ""
    hits: dict[str, set[str]] = {}
    tokens: dict[str, set[str]] = {}
    files = sorted(p for p in root.rglob("*") if p.is_file())
    print("### Downloaded files\n")
    for p in files:
        print(f"- `{p.relative_to(root)}` {p.stat().st_size:,} bytes")
    for p in files:
        rel = str(p.relative_to(root))
        if not zipfile.is_zipfile(p):
            scan(rel, p.read_bytes(), hits, tokens)
            continue
        scan_zip(rel, p, hits, tokens)

    print("\n### Strings that mention the CDN\n")
    if not hits:
        print("None found.")
    for text, where in sorted(hits.items()):
        print(f"- `{text}` in " + ", ".join(f"`{w}`" for w in sorted(where)[:4]))
    print("\n### Tokens\n")
    if not tokens:
        print("None found.")
    for token, where in sorted(tokens.items()):
        note = ""
        if known and token[0] == known[0]:
            note = " — **same as the known token**" if token == known else f" — differs from the known token `{known}`"
        print(f"- `{token}`{note} in " + ", ".join(f"`{w}`" for w in sorted(where)[:4]))


if __name__ == "__main__":
    main()

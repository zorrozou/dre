"""Remote-only ext fixtures. No device path is accepted by this generator."""
import json
from pathlib import Path
import os
import subprocess
import tempfile
import sys

from acceptance import digest, run_job, cli


# Pin the current driver independently from the binaries being compared.
CURRENT_EXT4 = "40"


def tool(*args, data=None):
    return subprocess.run(list(map(str, args)), input=data, capture_output=True,
                          timeout=90, check=True).stdout


def check(binary, source, expected, *extra, partial=False):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        s, candidates, receipts = run_job(binary, root, source, ["--driver", "ext4", *extra])
        plan = json.loads((root / "plan").read_text())
        assert plan["filesystems"] == [dict(name="ext4", version=CURRENT_EXT4)]
        assert all(x["driver"] == "ext4" for x in candidates)
        got = [(root / "out" / ("job-" + s["job_id"]) / r["file"]).read_bytes() for r in receipts]
        if sorted(got) != sorted(expected):
            print("expected lengths", list(map(len, expected)), "received", list(map(len, got)))
            print([(x["file"]["key"], x["grade"], x["readable"]) for x in candidates][:20])
            print(cli(binary, "query", "--work", root / "work", "--job", s["job_id"])["filesystems"])
            raise AssertionError("wrong bytes or extra output")
        assert (s["status"] == "partial") == partial, s
        return candidates


def image(binary, fs, block, inline):
    with tempfile.TemporaryDirectory() as tmp:
        base = Path(tmp).resolve()
        path = base / "scratch.img"
        with path.open("xb") as output:
            output.truncate(32 << 20)
        options = ["-O", "inline_data"] if inline else []
        tool("mkfs." + fs, "-q", "-F", "-b", block, *options, path)
        lost = b"unique-original" + bytes(range(1, 253)) * 92
        small = b"example inline payload" * 3
        # Alternating initialized and hole blocks create >4 distinct extents.
        sparse = b"".join(bytes([i if i % 2 else 0]) * block for i in range(1, 20))
        large = bytes(range(1, 252)) * 1401
        samples = {"lost": lost, "tiny": small, "sparse": sparse, "empty": b"", "large": large}
        lines = ["mkdir /docs"]
        for name, body in samples.items():
            (base / name).write_bytes(body)
            lines.append(f"write {base / name} /docs/{name}")
        lines += ["ln /docs/large /docs/link", "sif /docs/large links_count 2"]
        live = list(samples.values())
        if fs == "ext4" and not inline:
            lines += [f"write {base / 'empty'} /docs/falloc", "fallocate /docs/falloc 0 3",
                      f"sif /docs/falloc size {4 * block}"]
            live.append(bytes(4 * block))
        tool("debugfs", "-w", "-f", "-", path, data=("\n".join(lines) + "\n").encode())
        before = path.read_bytes()
        found = check(binary, before, live, "--include-live", "--directory", "docs")
        assert any({a["path"] for a in x["file"].get("links", [])} ==
                   {"docs/large", "docs/link"} for x in found)
        tool("debugfs", "-w", "-f", "-", path, data=b"rm /docs/lost\nrm /docs/tiny\n")
        after = path.read_bytes()
        assert before != after
        found = check(binary, after, [lost, small])
        assert len(found) == 2 and all(x["file"]["status"] == "deleted" for x in found)
        check(binary, after, [], "--directory", "docs")
        # Authorized subrange rebased to zero. Check actual unaligned physical offset.
        loc = after.index(lost[:32])
        prefixed = b"!" * 331 + after + b"Z" * 100
        found = check(binary, prefixed, [lost, small], "--read", f"331:{len(after)}")
        assert any(x["content"][0]["physical"] == 331 + loc for x in found)
        if block == 4096 and not inline:
            check(binary, after, [lost[:2048], lost[3072:], small],
                  "--gap", f"{loc + 2048}:1024", "--allow-partial", partial=True)
            tool("debugfs", "-w", "-R", f"setb {loc // block + 1}", path)
            check(binary, path.read_bytes(), [lost[:block], lost[2 * block:], small],
                  "--allow-partial", partial=True)
            if fs == "ext4":
                bad = bytearray(after)
                bad[1024 + 1020] ^= 1
                check(binary, bytes(bad), [], partial=True)
        print(fs, "block", block, "inline", inline, "passed", flush=True)


def kernel_image(fs, maps=None):
    with tempfile.TemporaryDirectory() as tmp:
        output = Path(tmp) / "disk.img"
        with output.open("xb") as disk:
            recipe = Path(__file__).with_name("create-kernel-image.sh").read_bytes()
            proc = subprocess.run(["sudo", "-n", "unshare", "--mount", "--propagation", "private",
                                   "/bin/bash", "-s", "--", fs], input=recipe, stdout=disk,
                                  stderr=subprocess.PIPE if maps is not None else None, timeout=180)
            if maps is not None:
                import json
                for line in proc.stderr.decode().splitlines():
                    if line.startswith("DRE-MAP "):
                        _, name, entries = line.split(maxsplit=2)
                        maps[name] = json.loads(entries)
                    else:
                        print(line, file=sys.stderr)
            proc.check_returncode()
        return output.read_bytes()


def mounted(binary):
    data = kernel_image("ext4")
    expected = [b"DRE-kernel-data\n" * 8192 + b"EndOfRecord", b"", b"abc"]
    c = check(binary, data, expected)
    assert len(c) == 3 and all(x["version"].startswith("jbd2-") for x in c)
    check(binary, data, [], "--directory", "project")
    # Destroy authenticated journal superblock checksum, not filesystem metadata.
    jpos = data.index(bytes.fromhex("c03b399800000004"))
    tampered = bytearray(data)
    tampered[jpos + 252] ^= 1
    c = check(binary, bytes(tampered), [], partial=True)
    assert all(x["grade"] == "unverified" for x in c)
    # Mutating a commit checksum must prevent old records from authorizing export.
    broken = bytearray(data)
    for off in range(0, len(broken), 4096):
        if broken[off:off+8] == bytes.fromhex("c03b399800000002"):
            broken[off+16] ^= 1
    assert broken != data
    check(binary, bytes(broken), [], partial=True)
    with tempfile.TemporaryDirectory() as tmp:
        swapped = Path(tmp) / "wrong-generation.img"
        swapped.write_bytes(data)
        # Membership is a diagnostic fault target, not a content oracle.
        item = next(x for x in check(binary, data, expected) if x["readable"] == 131083)
        key = item["file"]["key"]
        other = int(key["generation"]) ^ 123
        tool("debugfs", "-w", "-R", f"sif <{int(key['object'])}> generation {other}", swapped)
        check(binary, swapped.read_bytes(), [b"", b"abc"], partial=True)
    print("kernel ext4 + JBD2", [digest(b)[:12] for b in expected], flush=True)


if __name__ == "__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("Run on the designated lab with assertions enabled")
    exe = Path(sys.argv[1]).resolve()
    for cfg in (("ext4", 4096, False), ("ext4", 1024, False),
                ("ext4", 4096, True), ("ext2", 1024, False),
                ("ext3", 1024, False), ("ext3", 2048, False), ("ext3", 4096, False)):
        image(exe, *cfg)
    if os.getenv("DRE_PRIVATE_MOUNT") == "1":
        mounted(exe)

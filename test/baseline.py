"""Run independent tools on the same synthetic inputs in a private lab.

The generated private evidence directory is never part of the repository.
Only known bytes are scored. Output names, exit codes and metadata are
evidence for review, never ground truth for correctness.
"""
import argparse
import gzip
import json
import os
from pathlib import Path
from random import Random
import stat
import subprocess
import tempfile

from acceptance import cli, digest, record
from ext4 import kernel_image, tool

MIB = 1 << 20
COMMON = {"report": b"DRE-kernel-data\n" * 8192 + b"EndOfRecord",
          "empty": b"", "short": b"abc"}
SHARED = {"first": b"S"*MIB, "last": b"E"*MIB}


def save(path, obj):
    with path.open("x") as stream:
        # POSIX output names returned through surrogateescape need JSON
        # escapes. Never drop an occurrence or replace its original byte.
        json.dump(obj, stream, indent=2, ensure_ascii=True)
        stream.write("\n")


def store_image(root, name, body, targets, *, sparse=False):
    base = root / name
    base.mkdir(mode=0o700)
    path = base / "image"
    with path.open("xb") as image:
        if not sparse:
            image.write(body)
        else:
            # Only elide already-known zeros from a complete, pinned test
            # fixture. Never apply this shortcut to recovery candidates.
            block = bytes(65536)
            for i in range(0, len(body), len(block)):
                data = body[i:i+len(block)]
                if data == block:
                    image.seek(len(data), os.SEEK_CUR)
                else:
                    image.write(data)
            image.truncate(len(body))
    path.chmod(0o400)
    (base / "originals").mkdir()
    for key, value in targets.items():
        (base / "originals" / key).write_bytes(value)
    save(base / "truth.json", {
        "image": digest(body), "bytes": len(body),
        "truth": {k: {"length": len(b), "digest": digest(b)} for k, b in targets.items()},
    })
    return path


def inspect(path, originals, count):
    listing = []
    recovered = set()
    seen = set()
    if not path.is_dir() or path.is_symlink():
        return [], []
    for file in sorted(path.rglob("*")):
        info = file.lstat()
        rel = str(file.relative_to(path))
        if stat.S_ISLNK(info.st_mode):
            listing.append({"link": rel, "target": os.readlink(file)})
            continue
        if not stat.S_ISREG(info.st_mode):
            continue
        row = {"name": rel, "length": info.st_size, "role": "report"}
        identity = (info.st_dev, info.st_ino)
        if count(rel):
            row["role"] = "payload"
        if identity in seen:
            row["alias"] = True
        seen.add(identity)
        # Include the first triple-indirect 1 KiB page above 64 MiB.
        if info.st_size > 80*MIB:
            row["unscored"] = "size limit"
            listing.append(row)
            continue
        body = file.read_bytes()
        row["digest"] = digest(body)
        if row["role"] == "payload":
            row["matches"] = [k for k, b in originals.items() if b == body]
            if len(body) == 3*MIB and "first" in originals and "last" in originals:
                if body[:MIB] == originals["first"] and body[2*MIB:] == originals["last"]:
                    row["outer_ranges"] = True
                    row["middle"] = ("zero-filled" if body[MIB:2*MIB] == bytes(MIB) else
                                     "live-bytes" if body[MIB:2*MIB] == b"M"*MIB else "other")
                    recovered.update(("first", "last"))
            if body == b"live" or body == b"M"*MIB:
                row["live_bytes"] = True
            recovered.update(row["matches"])
        listing.append(row)
    return sorted(recovered), listing


def run_one(image, name, command, originals, payload, create=False, dre=False):
    work = image.parent / name
    work.mkdir()
    output = work / "out"
    if create or dre:
        output.mkdir()
    base_hash = digest(image.read_bytes())
    args = [str(v).replace("$INPUT", str(image)).replace("$OUT", str(output)) for v in command]
    status = {"name": name, "args": args, "tool": digest(Path(args[0]).read_bytes())}
    if dre:
        jobs = work / "jobs"
        jobs.mkdir()
        plan = cli(args[0], "plan", "--work", jobs, "--source", image, "--output", output, *args[1:])
        save(work / "plan.json", plan)
        args = [args[0], "run", "--plan", str(work / "plan.json"), "--approve", plan["id"]]
    status["executed"] = args
    with (work / "stdout").open("xb") as out, (work / "stderr").open("xb") as err:
        try:
            result = subprocess.run(args, cwd=work, stdin=subprocess.DEVNULL, stdout=out, stderr=err,
                                    timeout=210, check=False)
            status["exit"] = result.returncode
        except subprocess.TimeoutExpired:
            status["exit"] = "timeout"
    if digest(image.read_bytes()) != base_hash or stat.S_IMODE(image.stat().st_mode) != 0o400:
        raise RuntimeError("source image or mode changed")
    if dre and status["exit"] == 0:
        report = cli(args[0], "query", "--work", jobs, "--job", plan["id"])
        save(work / "report.json", report)
        status["result"] = report["summary"]
        objects = {i["id"]: i for i in report["candidates"] or ()}
        for r in report["receipts"] or ():
            actual = (output / ("job-"+plan["id"]) / r["file"]).read_bytes()
            assert r["verified"] and digest(actual) == r["sha256"]
            assert r["candidate_id"] in objects
    matches, files = inspect(output, originals, payload)
    status.update({"confirmed": matches, "unconfirmed": sorted(set(originals)-set(matches)),
                   "items": files})
    save(work / "inventory.json", status)
    counts = [row["length"] for row in files if row.get("role") == "payload"
              and not row.get("alias")]
    print(image.parent.name, name, status["exit"], ",".join(matches) or "none",
          "files", len(counts), "lengths", counts[:12], flush=True)
    return status


def manual_deletion(root):
    new = root / "mk.img"
    with new.open("xb") as stream:
        stream.truncate(32*MIB)
    tool("mkfs.ext4", "-F", "-q", "-b", "4096", new)
    cmds = ["mkdir /project"]
    for key, data in COMMON.items():
        (root / key).write_bytes(data)
        cmds.append(f"write {key} /project/{key}")
    for key in COMMON:
        cmds.append(f"rm /project/{key}")
    subprocess.run(["debugfs", "-w", "-f", "-", new], cwd=root, check=True, capture_output=True,
                   timeout=45, input=("\n".join(cmds)+"\n").encode())
    return new.read_bytes()


def cases(args, root, *, reference=None, sparse=False):
    old = args.tools
    dre = args.dre
    results = []

    def execute(label, data, truth, target, commands, extra=()):
        body = reference(label, truth) if reference is not None else data()
        image = store_image(root, label, body, truth, sparse=sparse)
        if sparse:
            assert digest(image.read_bytes()) == digest(body)
        del body
        outcomes = []
        for name, argv, count, create in commands:
            outcomes.append(run_one(image, name, argv, truth, count, create))
        for name, flags in [("dre", target), *extra]:
            outcomes.append(run_one(image, name, [dre, *flags], truth,
                                    lambda path: path.endswith((".bin", ".part")), dre=True))
        results.append([label, outcomes])
        save(image.parent / "comparison.json", outcomes)
        if any(x["exit"] != 0 for x in outcomes):
            print(label, "some commands failed, inspect private logs", flush=True)

    def ext(mode):
        def payload(path):
            return not path.endswith((".json", ".jsonl", ".log", ".csv"))
        tool_path = old / "ext4recover"
        cmd = ([args.ext_runner, tool_path, "--"+mode, "$OUT", "$INPUT"] if args.ext_runner
               else [tool_path, "--"+mode, "--dir", "$OUT", "$INPUT"])
        return ("previous-"+mode, cmd, payload, True)

    def xfs(name, *extra_args):
        command = [old / "xfsrecover-go", "-out", "$OUT", *extra_args, "$INPUT"]
        if name == "c":
            command = [old / "xfsrecover", "-q", "-o", "$OUT", "$INPUT"]
        return ("previous-"+name, command, lambda path: path.startswith(("files/", "partial/", "raw/")), False)

    execute("ext-unlink", lambda: kernel_image("ext4"), COMMON, ["--driver", "ext4"],
            [ext("journal"), ext("normal")])
    execute("ext-retained", lambda: manual_deletion(root), COMMON, ["--driver", "ext4"],
            [ext("normal"), ext("journal")])
    execute("xfs-share", lambda: kernel_image("xfs"), COMMON | SHARED, ["--driver", "xfs", "--allow-partial"],
            [xfs("c"), xfs("go"), xfs("go-partial", "-partial")],
            [("dre-default", ["--driver", "xfs"])])
    execute("xfs-lucene", lambda: kernel_image("xfs-join"), {"lucene": record()},
            ["--driver", "xfs", "--driver", "lucene"], [xfs("c"), xfs("go")])
    compressed = gzip.compress(Random(2).randbytes(9000), mtime=0)
    for name, item in [("envelope", record()), ("compound", args.fixture.read_bytes() if args.fixture else None)]:
        if not item:
            continue
        full = bytes(4096)+compressed+bytes(-len(compressed)%4096)+item+bytes(4096)
        execute(name, lambda full=full: full, {"gzip": compressed, "lucene": item},
                ["--driver", "gzip", "--driver", "lucene"],
                [("previous-carve", [old / "file_carver", "$INPUT", "--recover", "$OUT", "--json"],
                  lambda path: True, False)])
    save(root / "results.json", results)
    public = []
    misses = []
    for label, group in results:
        reference = [x for x in group if x["name"].startswith("previous-")]
        captured = set().union(*(set(o["confirmed"]) for o in reference))
        current = next(x for x in group if x["name"] == "dre")
        missed = sorted(captured - set(current["confirmed"]))
        misses.extend((label, key) for key in missed)
        public.append({
            "case": label,
            "targets": sorted(current["confirmed"] + current["unconfirmed"]),
            "previous_union": sorted(captured),
            "missing_previous": missed,
            "runs": [{"tool": x["name"], "exit": x["exit"], "matched": x["confirmed"],
                      "payload_files": sum(a.get("role") == "payload" and not a.get("alias")
                                           for a in x["items"]),
                      "shared_middle": [a["middle"] for a in x["items"] if a.get("outer_ranges")]}
                     for x in group],
        })
        print("union difference", label, missed, flush=True)
    save(root / "score.json", public)
    if misses:
        raise SystemExit("one or more previously recovered targets were missed")
    if any(x["exit"] != 0 for _, group in results for x in group):
        raise SystemExit("incomplete baseline: see private results")


if __name__ == "__main__":
    if not __debug__ or os.getuid() == 0 or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("Run unprivileged on the isolated lab")
    os.umask(0o077)
    p = argparse.ArgumentParser()
    for opt in ("dre", "tools", "evidence"):
        p.add_argument("--"+opt, type=Path, required=True)
    p.add_argument("--fixture", type=Path)
    p.add_argument("--sparse", action="store_true", help="Store known zero blocks sparsely and verify copies")
    p.add_argument("--ext-runner", type=Path)
    p.add_argument("--versions", type=Path, help="optional pinned revision list for private evidence only")
    args = p.parse_args()
    for key, path in vars(args).items():
        if isinstance(path, Path):
            setattr(args, key, path.resolve(strict=True))
    if args.fixture and (not args.fixture.is_file() or args.fixture.stat().st_size != 4272
                         or digest(args.fixture.read_bytes()) !=
                         "c9e482b09f8ffb9bacc154233f5f7a76ea50492573a395aacb8ab91e6a83f0a3"):
        raise SystemExit("unexpected optional compound fixture")
    dest = Path(tempfile.mkdtemp(prefix="comparison-", dir=args.evidence))
    print("private evidence", dest, flush=True)
    save(dest / "tools.json", {str(p.name): digest(p.read_bytes()) for p in
                               [args.dre, *(args.tools / k for k in
                                 ("ext4recover", "xfsrecover", "xfsrecover-go", "file_carver"))]})
    if args.versions:
        save(dest / "legacy_versions.json", args.versions.read_text().splitlines())
    with (dest / "signature_inventory.txt").open("xb") as inventory:
        subprocess.run([args.tools / "file_carver", "--self-check"], cwd=dest,
                       stdout=inventory, stderr=subprocess.STDOUT, timeout=45, check=True)
    cases(args, dest, sparse=args.sparse)

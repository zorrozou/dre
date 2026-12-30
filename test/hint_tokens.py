"""BM03b. Measure replies after a diagnostic job, not billed model usage."""
import argparse
import json
import math
import os
from pathlib import Path

from directory_hints import (HISTORY, OPTIONS, identity, job, make, output,
                             pages, require_lab, state, subset)
from querytokens import offline


def compact(raw):
    return (json.dumps(json.loads(raw), ensure_ascii=False, separators=(",", ":"))+"\n").encode()


def score(exe, ref, report, sample, questions, count, trial):
    overall, rows, blobs = pages(exe, ref)
    assert len(blobs) == math.ceil(len(rows)/256)
    all_cost = sum(map(count, blobs))
    minimized = sum(count(compact(blob)) for blob in blobs)
    for question, flags, expected in questions:
        stats, hit, replies = pages(exe, ref, *flags)
        assert hit == subset(report, rows, *flags) and len(hit) == expected
        assert stats["source_rows"] == overall["rows"] == len(rows)
        assert len(replies) == 1
        # A pre-existing local helper may return just the row array.
        # Count both such results; the byte strings must be identical.
        def projection(value):
            return (json.dumps(value, ensure_ascii=False, separators=(",", ":"))+"\n").encode()
        local = projection(subset(report, rows, *flags))
        direct = projection(hit)
        assert direct == local
        reply = count(replies[0])
        short = count(compact(replies[0]))
        assert reply < all_cost and short < minimized
        unit = "bytes" if count is len else "text"
        print("BM03b", unit, trial, sample, question, len(rows), expected, len(blobs),
              all_cost, reply, minimized, short, count(local), count(direct), flush=True)


def historical(exe, size, count, trial):
    image, truth = make(size, "parent-node-history")
    with job(exe, image, *OPTIONS, HISTORY) as ref:
        stamp = state(ref)
        report = json.loads(output(exe, "query", *ref))["directories"]
        assert report["status"] == "completed"
        assert identity(report) == truth | {("11", "2", b"lost+found")}
        answer = sorted((str(parent), name) for _, parent, name in truth if name == b"member.dat")
        assert len(answer) == 3 and len({p for p, _ in answer}) == 3
        questions = [
            ("all", ["--hint-name", "member.dat"], 3),
            ("parent", ["--hint-name", "member.dat", "--hint-parent", answer[1][0]], 1),
            ("absent", ["--hint-name", "member-old.dat"], 0),
        ]
        score(exe, ref, report, size, questions, count, trial)
        assert state(ref) == stamp


def ordinary(exe, sample, count, trial):
    # These names do not use the long, repeated padding of the HTree
    # fixture. One allocated object has a former name in a removed folder.
    raw, truth = make(4096, sample)
    with job(exe, raw, *OPTIONS) as ref:
        stamp = state(ref)
        report = json.loads(output(exe, "query", *ref))["directories"]
        wanted = {b"former", b"gone"} | ({b"big"} if sample == "indexed" else set())
        assert report["status"] == "completed"
        assert identity(report) == {t for t in truth if t[2] not in wanted} | {("11", "2", b"lost+found")}
        number, = [obj for obj, _, name in truth if name == b"visible.dat"]
        questions = [
            ("aliases", ["--hint-object", number], 2),
            ("unicode", ["--hint-name", "旧文件.txt"], 1),
            ("absent", ["--hint-name", "lost-member.dat"], 0),
        ]
        score(exe, ref, report, sample, questions, count, trial)
        assert state(ref) == stamp


def offline_counter():
    import tiktoken
    import tiktoken.load
    assert os.environ.get("TIKTOKEN_CACHE_DIR")
    tiktoken.load.read_file = offline
    assert tiktoken.__version__ == "0.12.0"
    encoder = tiktoken.get_encoding("o200k_base")

    def tokens(b):
        return len(encoder.encode_ordinary(b.decode("utf-8")))
    return tokens


if __name__ == "__main__":
    require_lab()
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("--bytes-only", action="store_true", help="verify the answers without an offline tokenizer")
    args = parser.parse_args()
    exe = args.exe.resolve(strict=True)
    tokens = len if args.bytes_only else offline_counter()
    for run in range(1, 2 if args.bytes_only else 4):
        for sample in ("small", "indexed"):
            ordinary(exe, sample, tokens, run)
        for step in (1024, 2048, 4096):
            historical(exe, step, tokens, run)

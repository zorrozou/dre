"""Count actual stdout with a previously cached tokenizer. No network or API calls."""
import json
import os
from pathlib import Path
import sys

from queryreports import BODY, GZIP, LUCENE, interruptions, job, lines, output, record


def offline(*args, **kwargs):
    raise RuntimeError("o200k_base must already be present in TIKTOKEN_CACHE_DIR")


def experiment(exe, worker, encoding):
    def count(b):
        return len(encoding.encode_ordinary(b.decode("utf-8")))

    def measure(label, ref, grade):
        def ask(*flags):
            return output(exe, "query", *ref, *flags)

        full = ask()
        decoded = json.loads(full)
        packed = json.dumps(decoded, ensure_ascii=False, separators=(",",":")).encode()
        simple, stats = ask("--summary"), ask("--stats")
        page = ask("--jsonl", "--grade", grade, "--limit", 5)
        h, rows = lines(page)
        assert h["stats"] == json.loads(stats)
        assert json.loads(simple) == decoded["summary"]
        selected = [x for x in decoded["candidates"] if x["grade"] == grade]
        assert h["matched"] == len(selected)
        assert [x["candidate_id"] for x in rows] == [x["id"] for x in selected[:5]]
        detail = output(exe, "explain", *ref, "--candidate", rows[0]["candidate_id"])
        assert json.loads(detail) == selected[0]
        expected={"single":(1,1), "two-drivers":(96,96), "fragments":(48,96), "folder":(128,128), "published":(70,0)}
        assert (len(decoded["candidates"]),len(decoded["receipts"] or []))==expected[label],label
        counts = tuple(map(count, (full, packed, simple, stats, page, detail)))
        print("FC09a tokens", label, len(decoded["candidates"]), len(decoded["receipts"] or []),
              *counts, sum(counts[-2:]), sum(counts[-3:]), flush=True)

    with job(exe, BODY, *GZIP) as ref:
        measure("single",ref,"verified")
    image = (BODY + record())*48
    with job(exe, image, *GZIP, *LUCENE) as ref:
        measure("two-drivers",ref,"verified")
    args = []
    for i in range(48):
        args.extend(("--gap",str(i*len(record())+2048)+":1024"))
    with job(exe, record()*48, *LUCENE, "--allow-partial", "--max-record", len(record()), *args) as ref:
        measure("fragments",ref,"partial")
    import squashfs
    files = {"docs/record-%03d.gz"%i:BODY for i in range(128)}
    image = squashfs.make(files,alias=False)
    with job(exe,image,"--driver","squashfs","--include-live","--check-stream","gzip") as ref:
        measure("folder",ref,"mapped")
    interruptions(exe, worker, measure)


if __name__ == "__main__":
    if (not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1"
            or not os.getenv("TIKTOKEN_CACHE_DIR") or not os.getenv("DRE_RESTART_TEST")):
        raise SystemExit("use the isolated lab with the tokenizer cache and restart helper")
    import tiktoken
    import tiktoken.load
    tiktoken.load.read_file = offline
    assert tiktoken.__version__=="0.12.0"
    experiment(Path(sys.argv[1]).resolve(), os.environ["DRE_RESTART_TEST"],
               tiktoken.get_encoding("o200k_base"))

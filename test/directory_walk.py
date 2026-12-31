"""IO01h. Require byte-identical diagnostic replies on saved jobs."""
import json
from pathlib import Path
import sys

from directory_batch import DETAIL, GROUP
from directory_coverage import COUNT, EXT, EXTRA, HISTORY, PIN, TREE, WIDE, NARROW
from directory_hints import job, make, output, pages, state
from xfs_v4_sparse import Sparse
from xfsdevices import require_lab


def compare(exe, prior, data, opts, tag):
    with job(prior, data, *opts) as ref:
        mark = state(ref)
        command = ("query", *ref)
        total = 0

        def both(*opts):
            nonlocal total
            cmd = (*command, *opts)
            raw = output(exe, *cmd)
            assert output(prior, *cmd) == raw, opts
            total += 1
            return json.loads(raw)

        seal = both(COUNT)["snapshot"]
        pin = (PIN, seal)
        for where in ((), ("--hint-state", "deleted"), ("--hint-chain", "gapped"),
                      ("--hint-name-contains", "missing-example"), ("--hint-folder-contains", "a")):
            result = both(COUNT, *pin, "--limit", 32, *where)
            summary = both(TREE, *pin, "--summary", *where)
            stats, rows, replies = pages(exe, ref, *pin, *where, limit=59, old=prior)
            total += len(replies)
            assert stats == summary and len(rows) == result["matched_rows"]
        n = len(both()["directories"]["entries"])
        for i in (0, n//2, n-1):
            both(DETAIL, i, *pin)
        for start in range(0, n, 64):
            refs = list(range(start, min(n, start+64)))[::-1]
            result = both(GROUP, ",".join(map(str, refs)), *pin)
            assert [x["entry_ref"] for x in result["items"]] == refs
        assert state(ref) == mark
        print("IO01h replies", tag, n, total, flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    old = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else exe
    data, _ = make(1024, "parent-node-history")
    compare(exe, old, data, (*EXT, WIDE, HISTORY), "ext4")
    sample = Sparse("sparse")
    compare(exe, old, sample.raw, EXTRA, "gap")
    compare(exe, old, sample.raw, (*EXTRA, NARROW), "xfs")

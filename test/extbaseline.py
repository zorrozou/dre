"""Optional ET03/ET04 comparisons. No private program ships with DRE."""
import argparse
import os
from pathlib import Path
import tempfile

from acceptance import digest
from baseline import run_one, save, store_image
import historical
import orphans


def compare(opts, base, name, raw, truth, modes, extra):
    image = store_image(base, name, raw, truth)
    outcomes = []
    for method in modes:
        old = [opts.ext_runner, opts.tool, "--"+method, "$OUT", "$INPUT"]
        rows = run_one(image, "old-"+method, old, truth,
                       lambda path: not path.endswith((".json", ".jsonl", ".log", ".csv")),
                       create=True)
        outcomes.append(rows)
    prior = set().union(*(x["confirmed"] for x in outcomes))
    for key, extra_args in [("dre", []), *extra]:
        argv = [opts.dre, "--driver", "ext4", *extra_args]
        rows = run_one(image, key, argv, truth, lambda p: p.endswith((".bin", ".part")), dre=True)
        outcomes.append(rows)
    save(image.parent/"comparison.json", outcomes)
    got = set(next(x for x in outcomes if x["name"] == "dre")["confirmed"])
    rows = []
    for x in outcomes:
        payloads = [i for i in x["items"] if i.get("role") == "payload" and not i.get("alias")]
        rows.append(dict(program=x["name"], exit=x["exit"], matches=x["confirmed"],
                         files=len(payloads), other=sum(not i.get("matches") for i in payloads)))
    checked = {r["program"]: set(r["matches"]) for r in rows}
    gaps = {m: sorted(checked["old-"+m] - checked["dre-"+m])
            for m in modes if "dre-"+m in checked}
    return dict(case=name, targets=len(truth), old_union=len(prior), dre=len(got), method_gaps=gaps,
                missing=sorted(prior-got), runs=rows)


def main():
    if not __debug__ or os.getuid() == 0 or os.getenv("DRE_REMOTE_LAB") != "1" or os.getenv("DRE_PRIVATE_MOUNT") != "1":
        raise SystemExit("Run unprivileged on the isolated lab")
    parser = argparse.ArgumentParser()
    for opt in ("evidence", "dre", "tool", "ext-runner", "versions"):
        parser.add_argument("--"+opt, type=Path, required=True)
    opts = parser.parse_args()
    for key, value in vars(opts).items():
        setattr(opts, key, value.resolve(strict=True))
    os.umask(0o077)
    base = Path(tempfile.mkdtemp(prefix="ext-comparison-", dir=opts.evidence))
    print("private evidence", base, flush=True)
    save(base/"versions.json", dict(legacy=opts.versions.read_text().splitlines(),
         executable=digest(opts.tool.read_bytes()), dre=digest(opts.dre.read_bytes())))
    report = []
    truth = dict(zip(("large", "short", "empty"), orphans.HELD))
    truth["closed"] = orphans.CLOSED
    for case in orphans.CASES:
        raw, _ = orphans.snapshot(case)
        report.append(compare(opts, base, "open-"+case, raw, truth,
                              ["orphan", "journal", "normal", "aggressive"],
                              [("dre-normal", list(orphans.NORMAL)), ("dre-orphan", list(orphans.ORPHAN)),
                               ("dre-journal", list(orphans.JOURNAL))]))
    for case in historical.CASES:
        raw, _, size = historical.make(case)
        expected = historical.original(case)
        assert len(expected) == size
        report.append(compare(opts, base, "pages-"+case, raw, {"former": expected},
                              ["journal", "normal", "aggressive"],
                              [("dre-normal", list(orphans.NORMAL)), ("dre-journal", list(orphans.JOURNAL))]))
    save(base/"scores.json", report)
    print("targets / old / dre / missed", [sum(r[k] for r in report)
          for k in ("targets", "old_union", "dre")], [r["missing"] for r in report], flush=True)
    if any(r["missing"] or any(r["method_gaps"].values()) or r["dre"] != r["targets"] or any(x["exit"] != 0 for x in r["runs"])
           for r in report):
        raise SystemExit("inspect incomplete comparison")


if __name__ == "__main__":
    main()

"""BM02a. Independently score whole exports from the BM01a rehearsal."""
from collections import Counter
import json
from pathlib import Path
import stat
import sys

from blind_exchange import bundle, digest, hexid, number, read_control, require
from blind_pack import measure
from blind_roundtrip import load_inputs
from xfsdevices import require_lab


def fingerprint(mark):
    require(hexid(mark["sha256"]) and number(mark["bytes"]), "invalid reference")
    return mark["sha256"], mark["bytes"]


def occurrence(item):
    return fingerprint(item), item.get("offset")


def reference(pack, manifest, key):
    require(stat.S_ISDIR(pack.lstat().st_mode) and stat.S_ISDIR((pack/"answers").lstat().st_mode),
            "expected private rehearsal pack")
    inputs = load_inputs(pack/"inputs", manifest)
    obj, raw = read_control(pack/"answers"/"key.json")
    require(key == raw["sha256"] and obj["schema"] == "dre-answers/1"
            and obj["manifest"] == measure(pack/"inputs"/"cases.json"), "wrong answer key")
    for spec, truth in zip(inputs, obj["cases"], strict=True):
        require(spec["case"] == truth["case"] and truth["targets"], "incorrect reference cases")
        positions = [occurrence(x) for x in truth["targets"]]
        require(len(set(positions)) == len(positions), "ambiguous reference occurrence")
        require(not ({pair for pair, _ in positions} & {fingerprint(x) for x in truth["excluded"]}),
                "ambiguous exclusion")
        for item in truth["targets"]:
            if spec["case"] in ("B03", "B05"):
                require(number(item.get("offset")), "missing carved position")
            else:
                require(item.get("path") and "offset" not in item, "missing reference path")
    return obj["cases"]


def location(case, detail, ref):
    if case not in ("B02", "B05"):
        return "not-required"
    if detail is None:
        return "unreported"
    if case == "B02":
        span = ref["range"]
        expected = dict(offset=span["offset"], length=span["bytes"], volume=span["volume"])
    else:
        expected = {k: ref[k] for k in ("array", "slots", "missing")}
    return "matched" if detail == expected else "different"


def assess(case, row, ref):
    # Only called after content and (where applicable) occurrence agree.
    if case in ("B03", "B05"):
        return "not-required", "not-required", True
    deleted = case == "B01"
    actual = row["status"]
    status = "unreported" if actual == "unknown" else (
        "matched" if actual == ("deleted" if deleted else "live") else "different")
    if row["original"] is None:
        path = "unreported"
    elif row["original"] != ref["path"]:
        path = "different"
    elif deleted and row["relation"] == "confirmed":
        # The original name matches, but this task has no current link.
        path = "overclaimed"
    else:
        path = row["relation"]
    ok = path in ("hint", "unreported") if deleted else path == "confirmed"
    return status, path, ok and status == "matched"


def evaluate(ref, item):
    case = item["case"]
    require(case == ref["case"], "case order changed")
    truth = ref["targets"]
    identities = {occurrence(v): i for i, v in enumerate(truth, 1)}
    expected = Counter(fingerprint(v) for v in truth)
    excluded = {fingerprint(v) for v in ref["excluded"]}
    found = Counter()
    mapped = {}
    rows = []
    for index, row in enumerate(item["rows"], 1):
        mark = fingerprint(row["payload"])
        fact = dict(export=index, excluded=mark in excluded, quality=row["quality"],
                    match="none", target=None, path=None, status=None)
        rows.append(fact)
        if row["quality"] != "whole":
            fact["match"] = "not-whole"
            continue
        if mark not in expected:
            fact["match"] = "outside" if fact["excluded"] else "unknown-body"
            continue
        found[mark] += 1
        target = identities.get((mark, row["offset"]))
        if target is None:
            fact["match"] = "unlocated" if row["offset"] is None else "wrong-position"
            continue
        status, path, ok = assess(case, row, truth[target-1])
        fact.update(target=target, path=path, status=status, match="accepted" if ok else "claim-mismatch")
        # Retain every row for the review. A deficient row cannot displace
        # a later, better-supported export of the same original.
        quality = (ok, path != "unreported", status == "matched")
        prior = mapped.get(target)
        if prior is None or prior[0] < quality:
            mapped[target] = quality, fact

    selected = [e for _, e in mapped.values()]
    for row in rows:
        if row["target"] is not None:
            row["selected"] = mapped[row["target"]][1] is row
    ordered = None
    if case == "B05" and len(selected) > 1:
        order = [v["target"] for v in sorted(selected, key=lambda s: s["export"])]
        ordered = order == sorted(order)
    where = location(case, item["identification"], ref)
    eligible = where in ("not-required", "matched") and ordered is not False
    targets = []
    for i in range(1, len(truth)+1):
        row = mapped[i][1] if i in mapped else None
        matches = row is not None and row["match"] == "accepted"
        targets.append(dict(target=i, export=row["export"] if row else None,
                            attributed=matches, accepted=eligible and matches))
    count = sum(t["accepted"] for t in targets)
    full = count == len(truth) == len(rows)
    return dict(case=case, state=item["state"], scan=item["scan"], assembly=item["assembly"],
                elapsed_ms=item["elapsed_ms"], interventions=item["interventions"], identification=where,
                ordered=ordered, targets=targets, rows=rows, body_pairs=sum((expected & found).values()),
                located=len(mapped), accepted=count, extra=len(rows)-len(mapped),
                outside=sum(r["excluded"] for r in rows), success=full)


def score(pack, manifest, key, folder, sealed):
    require_lab()
    run = bundle(folder, manifest)
    require(digest(run) == sealed, "export evidence changed")
    refs = reference(pack, manifest, key)
    cases = [evaluate(ref, item) for ref, item in zip(refs, run["cases"], strict=True)]
    total = {k: sum(c[k] for c in cases)
             for k in ("body_pairs", "located", "accepted", "outside", "extra", "success")}
    return dict(schema="recovery-scores/1", manifest=manifest, key=key, seal=sealed,
                product=run["product"], version=run["version"], binary=run["binary"], rig=run["rig"],
                permission=run["permission"], total=total, cases=cases)


if __name__ == "__main__":
    if len(sys.argv) != 6:
        raise SystemExit("expected PACK MANIFEST_PIN KEY_PIN EXPORTS SEAL_PIN")
    _, pack, manifest, key, folder, sealed = sys.argv
    print(json.dumps(score(Path(pack), manifest, key, Path(folder), sealed), sort_keys=True))

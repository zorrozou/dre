"""BM02b. Compare two independently sealed BM01a export sets."""
import json
from pathlib import Path
import sys

from blind_exchange import require
from blind_score import score


def condition(left, right):
    reasons = []
    for item in (left, right):
        if item["state"] in ("preview", "blocked", "not-run"):
            reasons.append(item["state"])
    for label in ("scan", "assembly"):
        if left[label] != right[label]:
            reasons.append(label)
    return sorted(set(reasons))


def disposition(a, b):
    if a:
        return "retained" if b else "lost"
    return "gained" if b else "neither"


def hazards(item):
    rows = item["rows"]
    return dict(excluded=item["outside"], extra=item["extra"],
                wrong_status=sum(r["status"] == "different" for r in rows),
                wrong_path=sum(r["path"] in ("different", "overclaimed") for r in rows),
                unmapped_whole=sum(r["match"] in ("outside", "unknown-body", "wrong-position")
                                   for r in rows))


def evaluate_pair(left, right):
    require(left["case"] == right["case"], "different tasks")
    reasons = condition(left, right)
    result = dict(case=left["case"], states=[c["state"] for c in (left, right)],
                  scans=[c["scan"] for c in (left, right)], assembly=[c["assembly"] for c in (left, right)],
                  comparable=not reasons, separated=reasons, targets=[], review=[])
    if reasons:
        return result

    def path(item, target):
        if target["export"] is not None:
            return item["rows"][target["export"]-1]["path"]

    for a, b in zip(left["targets"], right["targets"], strict=True):
        i = a["target"]
        require(i == b["target"], "different reference ordinals")
        paths = path(left, a), path(right, b)
        acceptance = disposition(a["accepted"], b["accepted"])
        found = disposition(a["export"] is not None, b["export"] is not None)
        result["targets"].append(dict(target=i, accepted=acceptance, located=found, paths=list(paths)))
        if acceptance == "lost" or found == "lost":
            result["review"].append(dict(target=i, change="lost"))
        if paths[0] in ("hint", "confirmed") and paths[1] not in (paths[0], "confirmed"):
            result["review"].append(dict(target=i, change="name-evidence"))
    first, second = hazards(left), hazards(right)
    result["hazards"] = [first, second]
    for k in first:
        if second[k] > first[k]:
            result["review"].append(dict(change=k))
    for metric, correct in (("identification", "matched"), ("ordered", True), ("success", True)):
        result[metric] = [v[metric] for v in (left, right)]
        if left[metric] == correct and right[metric] != correct:
            result["review"].append(dict(change=metric))
    return result


def pair(pack, manifest, key, left, first, right, second):
    # Always re-open both deliveries. Do not accept a score JSON instead.
    a = score(pack, manifest, key, left, first)
    b = score(pack, manifest, key, right, second)
    require(a["rig"] == b["rig"], "different rehearsal environment")
    require(first != second, "same sealed run")
    result = [evaluate_pair(x, y) for x, y in zip(a["cases"], b["cases"], strict=True)]
    metadata = [{k: run[k] for k in ("product", "version", "binary", "permission", "seal")} for run in (a, b)]
    counts = {k: sum(t["accepted"] == k for c in result for t in c["targets"])
              for k in ("retained", "lost", "gained", "neither")}
    counts["compared"] = sum(item["comparable"] for item in result)
    counts["separated"] = len(result)-counts["compared"]
    counts["review"] = sum(bool(item["review"]) for item in result)
    return dict(schema="recovery-comparison/1", manifest=manifest, key=key, rig=a["rig"],
                runs=metadata, cases=result, total=counts)


if __name__ == "__main__":
    if len(sys.argv) != 8:
        raise SystemExit("expected PACK MANIFEST_PIN KEY_PIN LEFT SEAL1 RIGHT SEAL2")
    _, root, manifest, key, left, first, right, second = sys.argv
    print(json.dumps(pair(Path(root), manifest, key, Path(left), first, Path(right), second), sort_keys=True))

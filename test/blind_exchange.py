"""BM01b. Freeze operator exports without reading the answer key.

For the five BM01a lab tasks only. No user-provided name becomes a path.
Keep the whole tree private and immutable while packaging and scoring.
"""
from hashlib import sha256
import json
from pathlib import Path
import re
import stat
import sys

from blind_pack import TASKS, measure, stamp
from blind_roundtrip import load_inputs
from xfsdevices import require_lab

MIB = 1 << 20
CASES = tuple(TASKS)
LIMIT = 128
STATES = ("exported", "empty", "preview", "blocked", "failed", "not-run")


def require(valid, reason):
    if not valid:
        raise ValueError(reason)


def digest(data):
    return sha256(json.dumps(data, sort_keys=True, separators=(",", ":"), allow_nan=False).encode()).hexdigest()


def fields(item, keys):
    require(type(item) is dict and set(item) == set(keys.split()), "unexpected record shape")


def label(s, maximum=128):
    return type(s) is str and 0 < len(s) <= maximum and s.strip() == s and s.isprintable()


def number(n, upper=(1 << 63)-1):
    return type(n) is int and 0 <= n <= upper


def hexid(value, length=64):
    return type(value) is str and len(value) == length and re.fullmatch("[0-9a-f]+", value)


def unique(pairs):
    obj = dict(pairs)
    require(len(pairs) == len(obj), "duplicate key")
    return obj


def plain_file(path, limit):
    s = path.lstat()
    require(stat.S_ISREG(s.st_mode) and s.st_nlink == 1 and not s.st_mode & 0o222,
            "expected a sealed regular file")
    require(s.st_size <= limit, "file exceeds rehearsal limit")
    return s


def read_control(path):
    s = plain_file(path, MIB)
    raw = path.read_bytes()
    require(len(raw) == s.st_size, "control changed")
    return json.loads(raw.decode("utf-8"), object_pairs_hook=unique), stamp(raw)


def inspect(path, limit):
    s = plain_file(path, limit)
    got = measure(path)
    require(got["bytes"] == s.st_size, "file changed")
    return got


def validate_row(case, row):
    fields(row, "quality original relation status offset")
    require(row["quality"] in ("whole", "fragment", "unknown"), "invalid delivery grade")
    require(row["status"] in ("deleted", "live", "unknown"), "invalid status")
    require(row["relation"] in ("confirmed", "hint", "unknown"), "invalid path evidence")
    original = row["original"]
    require((original is None) == (row["relation"] == "unknown"), "missing path evidence")
    require(original is None or label(original, 1024), "invalid path label")
    if case in ("B03", "B05"):
        require(original is None and row["status"] == "unknown", "unrequested filesystem claim")
        require(row["offset"] is None or number(row["offset"]), "invalid occurrence")
    else:
        require(row["offset"] is None, "unexpected carving offset")


def validate_identification(case, detail):
    if detail is None:
        return
    if case == "B02":
        fields(detail, "offset length volume")
        require(number(detail["offset"]) and number(detail["length"]) and detail["length"] > 0
                and hexid(detail["volume"], 32), "invalid volume description")
    elif case == "B05":
        fields(detail, "array slots missing")
        slots = detail["slots"]
        require(hexid(detail["array"], 32) and type(slots) is list and len(slots) == 2
                and all(number(n, 2) for n in [*slots, detail["missing"]])
                and sorted([*slots, detail["missing"]]) == [0, 1, 2], "invalid member assignment")
    else:
        raise ValueError("unexpected identification record")


def validate_case(case, item, permission):
    fields(item, "case state scan assembly parameters interventions elapsed_ms identification rows")
    require(item["case"] == case and item["state"] in STATES, "invalid task or state")
    require(item["scan"] in ("default", "deep", "custom", "none"), "invalid scan mode")
    require(item["assembly"] in ("automatic", "manual", "none"), "invalid assembly mode")
    require(label(item["parameters"], 2048), "record the parameter description")
    require(number(item["interventions"]) and number(item["elapsed_ms"]), "invalid measurement")
    rows = item["rows"]
    require(type(rows) is list and len(rows) <= LIMIT, "invalid export count")
    require(bool(rows) == (item["state"] == "exported"), "inconsistent export state")
    if item["state"] in ("blocked", "not-run"):
        require(item["scan"] == item["assembly"] == "none"
                and item["identification"] is None, "inactive task has scan claims")
    else:
        require(item["scan"] != "none", "missing scan mode")
        require((case == "B05") == (item["assembly"] != "none"), "missing or unexpected assembly mode")
        require(permission != "unverified", "permission not established")
        require(permission == "export" or item["state"] in ("preview", "failed"), "export unavailable")
    validate_identification(case, item["identification"])
    for row in rows:
        validate_row(case, row)


def bundle(folder, manifest):
    # Every payload and every raw operator record is hashed as supplied,
    # without trusting self-reported lengths or parsing a vendor log.
    require(stat.S_ISDIR(folder.lstat().st_mode), "missing export directory")
    run, control = read_control(folder/"run.json")
    fields(run, "schema manifest product version binary permission rig cases")
    require(run["schema"] == "recovery-exports/1" and hexid(manifest) and run["manifest"] == manifest,
            "wrong input or export schema")
    require(label(run["product"]) and label(run["version"]) and hexid(run["binary"]) and label(run["rig"]),
            "invalid run identity")
    require(run["permission"] in ("export", "preview", "unverified"), "invalid permission")
    require(type(run["cases"]) is list and len(run["cases"]) == len(CASES), "missing cases")
    expected = {"run.json"}
    remaining = 64*MIB
    for case, item in zip(CASES, run["cases"], strict=True):
        validate_case(case, item, run["permission"])
        record = case+".log"
        item["record"] = inspect(folder/record, 4*MIB)
        require(item["record"]["bytes"], "empty observation")
        expected.add(record)
        for i, row in enumerate(item["rows"], 1):
            name = f"{case}-{i:04d}.bin"
            row["payload"] = inspect(folder/name, remaining)
            remaining -= row["payload"]["bytes"]
            expected.add(name)
    require({p.name for p in folder.iterdir()} == expected, "unexpected exports")
    run["control"] = control
    return run


def freeze(inputs, manifest, folder):
    require_lab()
    load_inputs(inputs, manifest)
    return digest(bundle(folder, manifest))


if __name__ == "__main__":
    if len(sys.argv) != 4:
        raise SystemExit("expected INPUTS MANIFEST_SHA256 EXPORTS")
    print(freeze(Path(sys.argv[1]), sys.argv[2], Path(sys.argv[3])))

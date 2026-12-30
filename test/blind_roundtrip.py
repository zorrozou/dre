"""Rehearse BM01 input handoff with DRE alone in the private Linux lab."""
from collections import Counter
from copy import deepcopy
from hashlib import sha256
import json
from pathlib import Path
from shutil import copytree
import re
import stat
import sys
from time import monotonic_ns
from tempfile import TemporaryDirectory

from acceptance import cli
from blind_pack import TASKS, generate, measure, stamp, write_record
from compose_md import inspect
from restart import Job
from xfsdevices import require_lab


def regular(path):
    s = path.lstat()
    assert stat.S_ISREG(s.st_mode) and s.st_nlink == 1 and not s.st_mode & 0o222


def checked(path, pin):
    regular(path)
    assert re.fullmatch("[a-f0-9]{64}", pin)
    data = path.read_bytes()
    assert len(data) < 65536 and stamp(data)["sha256"] == pin
    return json.loads(data)


def load_inputs(public, pin):
    assert stat.S_ISDIR(public.lstat().st_mode)
    index = checked(public/"cases.json", pin)
    assert set(index) == {"schema", "cases"} and index["schema"] == "dre-cases/1"
    assert [c["case"] for c in index["cases"]] == list(TASKS)
    used = {"cases.json"}
    for c in index["cases"]:
        assert set(c) == {"case", "task", "inputs"} and c["task"] == TASKS[c["case"]]
        assert len(c["inputs"]) == (2 if c["case"] == "B05" else 1)
        for part in c["inputs"]:
            name = part["name"]
            assert re.fullmatch("[a-f0-9]{24}\\.img", name) and name not in used
            used.add(name)
            path = public/name
            regular(path)
            assert dict(name=name, **measure(path)) == part
    assert {p.name for p in public.iterdir()} == used
    return index["cases"]


def run(exe, public, pin, dest, *, observe=None):
    # Do not read a target digest, offset, device slot, or original name.
    cases = load_inputs(public, pin)
    binary = measure(exe)
    dest.mkdir(mode=0o700)
    outcome = []
    for case in cases:
        started = monotonic_ns()
        name = case["case"]
        inputs = [dict(id="disk"+str(i), path=str(public/item["name"]))
                  for i, item in enumerate(case["inputs"])]
        storage = dict(members=inputs, target="disk0")
        evidence = {}
        opts = ["--driver", "ext4"]
        if name == "B02":
            lab = dest/"find"
            lab.mkdir()
            _,_,r = inspect(exe, lab, storage, "--find-volumes", "--driver", "ext4")
            item, = r["volumes"]
            span = item["span"]
            evidence.update(range=span, volume=item["probe"]["volume_id"])
            opts += ["--read", f"{span['offset']}:{span['length']}", "--include-live"]
        elif name == "B04":
            opts += ["--include-live", "--directory", "inbox"]
        elif name == "B03":
            opts = ["--driver", "gzip"]
        elif name == "B05":
            lab = dest/"identify"
            lab.mkdir()
            plan,_,r = inspect(exe, lab, dict(members=inputs), "--inspect-md")
            choice, = cli(exe, "compose", "--plan", plan, "--list")["arrays"]
            missing, = choice["missing_slots"]
            array, = r["md"]["arrays"]
            evidence.update(missing=missing, array=array["array"],
                            slots=[array["members"].index(v["id"]) for v in inputs])
            storage = cli(exe, "compose", "--plan", plan, "--array", array["array"],
                          "--missing-slot", missing)
            opts = ["--driver", "gzip"]
        j = Job(exe, None, dest/name, storage, opts)
        p = j.plan()
        j.call("run", p)
        report = j.report(p)
        assert report["summary"]["status"] == "completed"
        rows = []
        receipts = report.get("receipts") or []
        objects = {v["id"]:v for v in report["candidates"] or []}
        files = j.files(p, report)
        for a, data in zip(receipts, files, strict=True):
            obj = objects[a["candidate_id"]]
            row = stamp(data)
            if name in ("B03","B05"):
                row["offset"] = obj["region"]["offset"] + a["logical"]["offset"]
            else:
                row["links"] = [dict(path=e["path"], proven=e["proven"], visibility=e["visibility"])
                                for e in obj["file"].get("links", [])]
                row["status"] = obj["file"]["status"]
            rows.append(row)
        if name == "B02":
            assert report["filesystems"][0]["probe"]["volume_id"] == evidence["volume"]
        if name in ("B02","B05"):
            state = json.loads((j.work/("job-"+p["id"])/"state.json").read_bytes())["body"]
            if name == "B05":
                assert report["coverage"]["missing"] == 0
            else:
                assert not report.get("coverage")
            evidence.update(source=state["source_digest"], rebuilt=(report.get("coverage") or {}).get("rebuilt",0))
        if observe is not None:
            observe(name, p, report, rows, evidence, files, monotonic_ns()-started)
        j.call("resume", p)
        same = j.report(p)
        assert same["receipts"] == report["receipts"] and same["candidates"] == report["candidates"]
        assert j.files(p, same) == j.files(p, report)
        outcome.append(dict(case=name, rows=rows, evidence=evidence))
        print("BM01a export", name, len(rows), sum(v["bytes"] for v in rows), flush=True)
    assert load_inputs(public, pin) == cases
    assert measure(exe) == binary
    result = dict(schema="dre-rehearsal/1", manifest=pin, binary=binary, cases=outcome)
    return write_record(dest/"outputs.json", result)["sha256"]


def judge(root, pins, dest, result_pin):
    verified = load_inputs(root/"inputs", pins["manifest"])
    assert stat.S_ISDIR(dest.lstat().st_mode)
    key = checked(root/"answers"/"key.json", pins["key"])
    assert key["schema"] == "dre-answers/1"
    assert key["manifest"] == measure(root/"inputs"/"cases.json")
    result = checked(dest/"outputs.json", result_pin)
    assert result["schema"] == "dre-rehearsal/1" and result["manifest"] == pins["manifest"]
    for case in result["cases"]:
        # Re-read every delivered body. Never use a path supplied in a report.
        assert case["case"] in TASKS
        assert stat.S_ISDIR((dest/case["case"]).lstat().st_mode)
        folder = dest/case["case"]/"out"
        assert stat.S_ISDIR(folder.lstat().st_mode)
        exported = Counter()
        for path in folder.rglob("*"):
            s = path.lstat()
            if stat.S_ISDIR(s.st_mode):
                continue
            assert stat.S_ISREG(s.st_mode) and s.st_nlink == 1
            data = measure(path)
            exported[(data["sha256"],data["bytes"])] += 1
        assert exported == Counter((row["sha256"],row["bytes"]) for row in case["rows"])
    compare(verified, key, result)


def compare(verified, key, result, quiet=False):
    for spec, ref, recovered in zip(verified, key["cases"], result["cases"], strict=True):
        name = spec["case"]
        assert name == ref["case"] == recovered["case"]
        expected, actual, info = ref["targets"], recovered["rows"], recovered["evidence"]
        def identity(row):
            return row["sha256"], row["bytes"], row.get("offset")
        assert Counter(map(identity, actual)) == Counter(map(identity, expected)), name
        if name == "B05":
            assert list(map(identity, actual)) == list(map(identity, expected))
        assert not ({t["sha256"] for t in ref["excluded"]} & {v["sha256"] for v in actual})
        if name in ("B01","B02","B04"):
            links = {t["sha256"]:t["path"] for t in expected}
            for row in actual:
                if name == "B01":
                    assert row["status"] == "deleted"
                    assert row["links"] == [dict(path=links[row["sha256"]], proven=False, visibility="deleted")]
                else:
                    assert row["status"] == "live"
                    assert row["links"] == [dict(path=links[row["sha256"]], proven=True, visibility="visible")]
        if name in ("B02","B05"):
            source = ref["range" if name == "B02" else "logical"]
            if name == "B02":
                assert info["range"] == dict(offset=source["offset"], length=source["bytes"])
                assert info["rebuilt"] == 0 and info["volume"] == source["volume"]
            else:
                for k in ("missing", "array", "slots"):
                    assert info[k] == ref[k]
                assert info["rebuilt"] == source["bytes"]//3
            assert info["source"] == sha256(bytes.fromhex(source["sha256"])+sha256(b"").digest()).hexdigest()
        if not quiet:
            print("BM01a checked", name, len(actual), len(ref["excluded"]), info.get("rebuilt",0), flush=True)


def controls(exe, root, pins, dest, result_pin):
    catalog = load_inputs(root/"inputs", pins["manifest"])
    key = checked(root/"answers"/"key.json", pins["key"])
    result = checked(dest/"outputs.json", result_pin)
    failed = 0

    def reject(call):
        nonlocal failed
        try:
            call()
        except (AssertionError, ValueError, FileExistsError):
            failed += 1
            return
        raise AssertionError("accepted altered rehearsal", failed)

    def duplicate_offset(cases):
        rows = cases[2]["rows"]
        same = next(key for key, n in Counter(v["sha256"] for v in rows).items() if n == 2)
        a,b = [v for v in rows if v["sha256"] == same]
        assert a["offset"] != b["offset"]
        a["offset"] = b["offset"]

    # Each change must be found even given a newly encoded result file.
    for change in [
        lambda c: c.reverse(),
        lambda c: c.pop(),
        lambda c: c[0]["rows"][0]["links"][0].update(proven=True),
        lambda c: c[0]["rows"][0].update(status="live"),
        lambda c: c[0]["rows"][0].update(key["cases"][0]["excluded"][0]),
        lambda c: c[1]["evidence"]["range"].update(offset=0),
        lambda c: c[1]["evidence"].update(volume=""),
        lambda c: c[2]["rows"].pop(),
        lambda c: c[2]["rows"].append(c[2]["rows"][0]),
        duplicate_offset,
        lambda c: c[2]["rows"][1].update(key["cases"][2]["excluded"][0]),
        lambda c: c[3]["rows"][0]["links"][0].update(path="elsewhere/name"),
        lambda c: c[3]["rows"][1].update(key["cases"][3]["excluded"][0]),
        lambda c: c[4]["evidence"].update(rebuilt=0),
        lambda c: c[4]["evidence"].update(missing=4),
        lambda c: c[4]["evidence"]["slots"].reverse(),
        lambda c: c[4]["evidence"].update(source="0"*64),
        lambda c: c[4]["rows"].reverse(),
    ]:
        altered = deepcopy(result)
        change(altered["cases"])
        reject(lambda: compare(catalog, key, altered, quiet=True))
    reject(lambda: generate(root))
    reject(lambda: run(exe, root/"inputs", pins["manifest"], dest))
    reject(lambda: judge(root, dict(pins, key=result_pin), dest, result_pin))
    reject(lambda: judge(root, pins, dest, pins["manifest"]))
    reject(lambda: load_inputs(root/"inputs", pins["key"]))
    # Keep the source read-only. A stray export must also fail independent checking.
    extra = dest/"B04"/"out"/"extra"
    extra.write_bytes(b"not an authorized export")
    reject(lambda: judge(root, pins, dest, result_pin))
    extra.unlink()
    original = next(p for p in (dest/"B01"/"out").rglob("*") if p.is_file())
    # Exercise byte rechecking separately from report validation, only on
    # a copy in this rehearsal's fresh output directory.
    shifted = dest/"saved"
    original.rename(shifted)
    different = bytearray(shifted.read_bytes())
    different[0] ^= 1
    original.write_bytes(different)
    reject(lambda: judge(root, pins, dest, result_pin))
    original.unlink()
    shifted.rename(original)
    inputs = dest/"input-controls"
    copytree(root/"inputs", inputs)
    stray = inputs/"answer.txt"
    stray.write_bytes(b"stray")
    reject(lambda: load_inputs(inputs, pins["manifest"]))
    stray.unlink()
    # Work on a disposable copy, without changing the original source bytes.
    sample = inputs/catalog[2]["inputs"][0]["name"]
    held = dest/"held"
    sample.rename(held)
    sample.symlink_to(held)
    reject(lambda: load_inputs(inputs, pins["manifest"]))
    sample.unlink()
    bad = bytearray(held.read_bytes())
    bad[8] ^= 1
    sample.write_bytes(bad)
    sample.chmod(0o400)
    reject(lambda: load_inputs(inputs, pins["manifest"]))
    sample.unlink()
    held.rename(sample)
    assert load_inputs(inputs, pins["manifest"]) == catalog and failed == 28
    assert load_inputs(root/"inputs", pins["manifest"]) == catalog
    print("BM01a refused", failed, flush=True)


def rehearsal(exe, absent=None):
    with TemporaryDirectory() as td:
        base = Path(td).resolve()
        pack, trial = base/"pack", base/"trial"
        pins = generate(pack, absent=absent)
        report = run(exe, pack/"inputs", pins["manifest"], trial)
        judge(pack, pins, trial, report)
        controls(exe, pack, pins, trial, report)


if __name__ == "__main__":
    require_lab()
    if len(sys.argv) == 2:
        rehearsal(Path(sys.argv[1]).resolve(strict=True))
    elif len(sys.argv) == 6 and sys.argv[1] == "run":
        # The operator needs the inputs directory and its independently
        # recorded pin. No answer key or answer locator is supplied.
        _,_,exe,inputs,manifest,dest = sys.argv
        pin = run(Path(exe).resolve(strict=True), Path(inputs).absolute(), manifest, Path(dest))
        print("BM01a result", pin)
    elif len(sys.argv) == 7 and sys.argv[1] == "score":
        _,_,root,manifest,key,dest,report = sys.argv
        judge(Path(root), dict(manifest=manifest, key=key), Path(dest), report)
    else:
        raise SystemExit("expected DRE, run DRE INPUTS MANIFEST_PIN OUT, or score ROOT MANIFEST_PIN KEY_PIN OUT RESULT_PIN")

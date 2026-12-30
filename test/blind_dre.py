"""BM01b. Map DRE receipts into the same format as manual lab exports."""
from copy import deepcopy
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from blind_pack import generate, measure, put, write_record
from blind_roundtrip import judge, run
from blind_exchange import bundle, digest, freeze
from xfsdevices import require_lab


def capture(exe, inputs, pin, trial, folder, *, rig="linux-rehearsal"):
    require_lab()
    folder.mkdir(mode=0o700)
    binary = measure(exe)["sha256"]
    record = dict(schema="recovery-exports/1", manifest=pin, product="DRE",
                  version="build-"+binary, binary=binary, permission="export", rig=rig, cases=[])

    def observe(case, plan, report, rows, evidence, files, elapsed):
        write_record(folder/(case+".log"), dict(plan=plan, report=report, evidence=evidence))
        hints = None
        if case == "B02":
            hints = dict(volume=evidence["volume"], **evidence["range"])
        if case == "B05":
            hints = {k: evidence[k] for k in ("array", "slots", "missing")}
        description = {
            "B01": "ext4 deleted", "B02": "find-volumes ext4 then include-live",
            "B03": "gzip", "B04": "ext4 include-live directory inbox",
            "B05": "inspect-md compose sole array and absent slot then gzip",
        }
        case_log = dict(case=case, state="exported" if files else "empty", scan="default",
                        assembly="automatic" if case == "B05" else "none",
                        parameters=description[case], interventions=0, elapsed_ms=elapsed//1000000,
                        identification=hints, rows=[])
        for i, (meta, data) in enumerate(zip(rows, files, strict=True), 1):
            info = put(folder/f"{case}-{i:04d}.bin", data)
            assert all(meta[k] == v for k, v in info.items())
            original, relation = None, "unknown"
            if meta.get("links"):
                link, = meta["links"]
                original = link["path"]
                relation = "confirmed" if link["proven"] else "hint"
            case_log["rows"].append(dict(quality="whole", original=original,
                                         status=meta.get("status", "unknown"),
                                         relation=relation, offset=meta.get("offset")))
        record["cases"].append(case_log)

    trial_pin = run(exe, inputs, pin, trial, observe=observe)
    write_record(folder/"run.json", record)
    return trial_pin, freeze(inputs, pin, folder)


def controls(folder, pin, frozen):
    run = folder/"run.json"
    control = json.loads(run.read_bytes())
    expected = bundle(folder, pin)
    assert digest(expected) == frozen
    for item in expected["cases"]:
        print("BM01b frozen", item["case"], len(item["rows"]), item["assembly"], flush=True)

    def reject():
        try:
            bundle(folder, pin)
        except (ValueError, OSError):
            return
        raise AssertionError("unbound observation or output")

    def rewrite(path, body):
        path.unlink()
        put(path, body)

    invalid = [
        ((), "manifest", "f"*64), ((), "permission", "preview"), ((), "version", ""),
        ((), "binary", "unknown"), ((), "rig", " "), ((), "cases", control["cases"][1:]),
        ((), "schema", "other"), ((), "path", "unexpected"),
        (("cases", 0), "state", "preview"), (("cases", 0), "state", "failed"),
        (("cases", 0), "rows", []), (("cases", 0), "scan", "unreported"),
        (("cases", 0), "interventions", -1), (("cases", 0), "elapsed_ms", True),
        (("cases", 1, "identification"), "length", 0),
        (("cases", 2, "rows", 0), "offset", False),
        (("cases", 3, "rows", 1), "relation", "unknown"),
        (("cases", 3, "rows", 2), "quality", "preview"),
        (("cases", 4), "assembly", "none"),
        (("cases", 4, "identification"), "slots", [1, 1]),
    ]
    limited = deepcopy(control)
    limited["cases"][1]["rows"] *= 43
    invalid.append(((), "cases", limited["cases"]))
    original = run.read_bytes()
    for path, field, value in invalid:
        changed = deepcopy(control)
        item = changed
        for key in path:
            item = item[key]
        item[field] = value
        rewrite(run, json.dumps(changed).encode())
        reject()
    rewrite(run, b'{"rig":"other",'+original[1:])
    reject()
    rewrite(run, original)
    extra, first = folder/"extra", folder/"B01-0001.bin"
    put(extra, b"unlisted")
    reject()
    extra.unlink()
    first.chmod(0o600)
    reject()
    first.chmod(0o400)
    saved = first.read_bytes()
    first.unlink()
    reject()
    first.symlink_to("B01-0002.bin")
    reject()
    first.unlink()
    os.link(folder/"B01-0002.bin", first)
    reject()
    first.unlink()
    put(first, saved)
    # Enforce both byte bounds using sparse scratch files before reading.
    for path, limit in ((first, 64), (folder/"B02.log", 4), (run, 1)):
        old = path.read_bytes()
        path.unlink()
        with path.open("xb") as file:
            file.truncate((limit << 20)+1)
        path.chmod(0o400)
        reject()
        rewrite(path, old)
    for path in (first, folder/"B05.log", run):
        data = path.read_bytes()
        replacement = data+b" " if path == run else bytes([data[0]^1])+data[1:]
        rewrite(path, replacement)
        assert digest(bundle(folder, pin)) != frozen
        rewrite(path, data)
    assert bundle(folder, pin) == expected
    print("BM01b controls", len(invalid)+9, 3, flush=True)


def rehearsal(exe):
    with TemporaryDirectory() as temp:
        lab = Path(temp).resolve()
        root, trial, folder = lab/"pack", lab/"trial", lab/"exchange"
        pins = generate(root)
        result, frozen = capture(exe, root/"inputs", pins["manifest"], trial, folder)
        judge(root, pins, trial, result)
        controls(folder, pins["manifest"], frozen)
        assert freeze(root/"inputs", pins["manifest"], folder) == frozen
        print("BM01b original checked again", flush=True)


if __name__ == "__main__":
    require_lab()
    if len(sys.argv) == 2:
        rehearsal(Path(sys.argv[1]).resolve(strict=True))
    elif len(sys.argv) == 8 and sys.argv[1] == "run":
        _, _, exe, inputs, pin, trial, folder, rig = sys.argv
        a, b = capture(Path(exe).resolve(strict=True), Path(inputs).absolute(), pin,
                       Path(trial), Path(folder), rig=rig)
        print(json.dumps(dict(dre=a, exports=b)))
    else:
        raise SystemExit("expected DRE or run DRE INPUTS MANIFEST_PIN TRIAL EXPORTS RIG")

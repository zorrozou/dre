"""BM02a. Re-run the operator and reviewer as separate commands."""
from copy import deepcopy
import json
from pathlib import Path
from shutil import copytree
import subprocess
import sys
from tempfile import TemporaryDirectory

from blind_exchange import freeze
from blind_pack import generate, put, write_record
from blind_score import reference, score
from xfsdevices import require_lab


def command(script, *args):
    run = subprocess.run([sys.executable, Path(__file__).with_name(script), *args],
                         check=True, timeout=180, stdout=subprocess.PIPE)
    return run.stdout.decode().strip().splitlines()[-1]


def separate(exe, root):
    pack = root/"pack"
    pins = generate(pack)
    public = root/"public"
    copytree(pack/"inputs", public)
    folder = root/"exports"
    trial = root/"trial"
    manifest = pins["manifest"]
    result = json.loads(command("blind_dre.py", "run", exe, public, manifest, trial, folder, "rehearsal"))
    seal = command("blind_exchange.py", public, manifest, folder)
    assert result["exports"] == seal
    assert command("blind_roundtrip.py", "score", pack, manifest, pins["key"], trial, result["dre"]).startswith(
        "BM01a checked B05 ")
    verified = json.loads(command("blind_score.py", pack, manifest, pins["key"], folder, seal))
    assert verified == score(pack, manifest, pins["key"], folder, seal)
    return pack, pins, folder, seal, verified


def controls(pack, pins, folder, sealed, original):
    public = pack/"inputs"
    manifest, key = pins["manifest"], pins["key"]
    refs = reference(pack, manifest, key)
    run = json.loads((folder/"run.json").read_bytes())

    def rejected(*args):
        try:
            score(*args)
        except (ValueError, AssertionError, FileNotFoundError):
            return
        raise AssertionError("accepted unbound inputs")

    def other(v):
        return ("1" if v[0] == "0" else "0")+v[1:]

    rejected(pack, other(manifest), key, folder, sealed)
    rejected(pack, manifest, other(key), folder, sealed)
    rejected(pack, manifest, key, folder, other(sealed))
    print("BM02a pins", 3, flush=True)

    count = 0

    def variant(n, edit=None, change=None):
        nonlocal count
        with TemporaryDirectory(dir=folder.parent) as temp:
            dest = Path(temp)/"incoming"
            copytree(folder, dest)
            doc = deepcopy(run)
            case = doc["cases"][n-1]
            if edit:
                edit(case)
            if change:
                change(case, dest)
            (dest/"run.json").unlink()
            write_record(dest/"run.json", doc)
            rejected(pack, manifest, key, dest, sealed)
            frozen = freeze(public, manifest, dest)
            out = score(pack, manifest, key, dest, frozen)
            assert frozen != sealed
            for i, pair in enumerate(zip(original["cases"], out["cases"], strict=True), 1):
                if n != i:
                    assert pair[0] == pair[1]
            count += 1
            return out["cases"][n-1]

    def claim(n, **values):
        return variant(n, lambda item: item["rows"][0].update(values))

    a = claim(1, relation="confirmed")
    assert a["rows"][0]["path"] == "overclaimed" and a["accepted"] == 2
    a = claim(1, original=None, relation="unknown")
    assert a["rows"][0]["path"] == "unreported" and a["accepted"] == 3
    assert claim(1, status="live")["accepted"] == 2
    assert claim(4, original="elsewhere/other")["accepted"] == 2
    assert claim(4, relation="hint")["accepted"] == 2
    assert claim(4, status="unknown")["accepted"] == 2
    assert claim(4, quality="unknown")["accepted"] == 2
    print("BM02a name-and-grade", count, flush=True)

    def blocked(n, state):
        def withhold(item, dest):
            for p in dest.glob(item["case"]+"-*.bin"):
                p.unlink()
            item.update(state=state, rows=[])
            if state in ("blocked", "not-run"):
                item.update(scan="none", assembly="none", identification=None)
        a = variant(n, change=withhold)
        assert a["state"] == state and a["accepted"] == a["body_pairs"] == 0 and not a["success"]

    for state in ("preview", "empty", "failed", "not-run", "blocked"):
        blocked(5, state)
    print("BM02a withheld", 5, flush=True)

    def replace(data):
        def apply(item, dest):
            path = dest/(item["case"]+"-0001.bin")
            new = data(path.read_bytes())
            path.unlink()
            put(path, new)
        return apply

    # The excluded file was put in a different directory when making
    # the sample. Read it with a reference program, never with DRE.
    name = refs[3]["targets"][1]["path"].split("/")[-1]
    assert name.startswith("entry-") and name[6:].isalnum()
    task = json.loads((public/"cases.json").read_bytes())["cases"][3]
    image = public/task["inputs"][0]["name"]
    wrong = subprocess.run(["debugfs", "-R", "cat /elsewhere/"+name, image], check=True,
                           capture_output=True, timeout=30).stdout
    a = variant(4, change=replace(lambda _: wrong))
    assert a["outside"] == 1 and a["accepted"] == 2 and a["rows"][0]["match"] == "outside"
    a = variant(3, change=replace(lambda b: b[:-1]))
    assert a["rows"][0]["match"] == "unknown-body" and a["accepted"] == 2
    a = variant(3, lambda item: item["rows"][0].update(quality="fragment"), replace(lambda b: b[:-1]))
    assert a["rows"][0]["match"] == "not-whole" and a["accepted"] == 2
    print("BM02a outside-and-short", 3, flush=True)

    occurrences = [t["offset"] for t in refs[2]["targets"]]
    a = claim(3, offset=None)
    assert a["body_pairs"] == 3 and a["located"] == a["accepted"] == 2
    a = claim(3, offset=occurrences[0]+1)
    assert a["rows"][0]["match"] == "wrong-position" and a["located"] == 2
    a = claim(3, offset=occurrences[2])
    assert a["body_pairs"] == 3 and a["located"] == a["accepted"] == 2 and a["extra"] == 1
    assert sum(r.get("selected", False) for r in a["rows"]) == 2

    def duplicate(item, dest):
        item["rows"].append(deepcopy(item["rows"][0]))
        item["rows"][0].update(status="unknown")
        put(dest/"B04-0004.bin", (dest/"B04-0001.bin").read_bytes())

    a = variant(4, change=duplicate)
    assert a["accepted"] == 3 and not a["success"] and a["extra"] == 1
    assert not a["rows"][0]["selected"] and a["rows"][3]["selected"]
    print("BM02a occurrences", 4, flush=True)

    def reversed_files(item, dest):
        item["rows"].reverse()
        first, last = dest/"B05-0001.bin", dest/"B05-0002.bin"
        x, y = first.read_bytes(), last.read_bytes()
        first.unlink()
        last.unlink()
        put(first, y)
        put(last, x)

    a = variant(5, change=reversed_files)
    assert a["located"] == 2 and not a["ordered"] and a["accepted"] == 0
    for n in (2, 5):
        a = variant(n, lambda item: item.update(identification=None))
        assert a["identification"] == "unreported" and a["accepted"] == 0
    a = variant(5, lambda item: item["identification"]["slots"].reverse())
    assert a["identification"] == "different" and a["accepted"] == 0 and a["located"] == 2
    a = variant(2, lambda item: item["identification"].update(offset=0))
    assert a["identification"] == "different" and a["accepted"] == 0 and a["located"] == 3
    def short_batch(item, dest):
        item["rows"].pop()
        (dest/"B05-0002.bin").unlink()

    a = variant(5, change=short_batch)
    assert a["located"] == a["accepted"] == 1 and not a["success"] and a["ordered"] is None
    assert a["targets"][0]["accepted"] and not a["targets"][1]["accepted"]
    print("BM02a volume-and-array", 6, flush=True)
    assert score(pack, manifest, key, folder, sealed) == original
    print("BM02a reviewed", count, flush=True)


if __name__ == "__main__":
    require_lab()
    with TemporaryDirectory() as td:
        material = separate(Path(sys.argv[1]).resolve(strict=True), Path(td).resolve())
        result = material[-1]
        assert result["total"] == dict(body_pairs=14, located=14, accepted=14, extra=0, outside=0, success=5)
        print("BM02a baseline", *(result["total"][k] for k in
              ("body_pairs", "located", "accepted", "extra", "outside", "success")), flush=True)
        controls(*material)

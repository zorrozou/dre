"""Compare two real DRE runs. All deliberate differences use copies."""
import json
from pathlib import Path
from shutil import copytree
import sys
from tempfile import TemporaryDirectory

from blind_compare import pair
from blind_exchange import freeze
from blind_judge import separate, command
from blind_pack import put, write_record
from xfsdevices import require_lab


def exercise(root, exe):
    pack, pins, left, first, _ = separate(exe, root)
    manifest, key = pins["manifest"], pins["key"]
    right = root/"second"
    raw = command("blind_dre.py", "run", exe, root/"public", manifest, root/"second-work", right, "rehearsal")
    second = json.loads(raw)["exports"]
    clean = json.loads(command("blind_compare.py", pack, manifest, key, left, first, right, second))
    prefix = pack, manifest, key

    def compare(a, b):
        return pair(*prefix, *a, *b)

    before, after = (left, first), (right, second)
    assert compare(before, after) == clean
    assert clean["total"] == dict(retained=14, lost=0, gained=0, neither=0, compared=5, separated=0, review=0)
    print("BM02b repeated", 5, 14, 0, flush=True)

    def change(name, edit):
        dest = root/name
        copytree(right, dest)
        control = dest/"run.json"
        run = json.loads(control.read_bytes())
        edit(run, dest)
        control.unlink()
        write_record(control, run)
        return dest, freeze(pack/"inputs", manifest, dest)

    def reject(a, b):
        try:
            compare(a, b)
        except ValueError:
            return
        raise AssertionError("incomparable runs")

    reject(before, before)
    reject(before, (right, first))
    reject(before, change("other", lambda doc, _: doc.update(rig="elsewhere")))
    print("BM02b refused", 3, flush=True)

    def omit(index):
        def edit(doc, dest):
            item = doc["cases"][3]
            item["rows"].pop(index)
            (dest/f"B04-{index+1:04d}.bin").unlink()
            for n in range(index+2, 4):
                (dest/f"B04-{n:04d}.bin").rename(dest/f"B04-{n-1:04d}.bin")
        return edit

    a, b = change("one", omit(0)), change("two", omit(1))
    swapped = compare(a, b)
    counts = swapped["total"]
    assert counts == dict(retained=12, lost=1, gained=1, neither=0, compared=5, separated=0, review=1)
    case = swapped["cases"][3]
    assert case["success"] == [False, False]
    assert {x["accepted"] for x in case["targets"]} == {"lost", "gained", "retained"}
    assert {x["change"] for x in case["review"]} == {"lost", "name-evidence"}
    reversed_case = compare(b, a)["cases"][3]
    for x, y in zip(case["targets"], reversed_case["targets"], strict=True):
        assert (x["accepted"], y["accepted"]) in (("lost", "gained"), ("gained", "lost"), ("retained", "retained"))
    print("BM02b equal-count", 13, 13, 12, 1, 1, flush=True)

    def mix(doc, dest):
        b1, b2, b3, b4, b5 = doc["cases"]
        b1.update(scan="deep")
        b2.update(scan="custom")
        b5.update(assembly="manual", interventions=1)
        for item, state in ((b3, "preview"), (b4, "not-run")):
            item.update(state=state, rows=[])
            if state == "not-run":
                item.update(scan="none")
            for path in dest.glob(item["case"]+"-*.bin"):
                path.unlink()

    split = compare(before, change("modes", mix))
    assert split["total"] == dict(retained=0, lost=0, gained=0, neither=0, compared=0, separated=5, review=0)
    assert [x["separated"] for x in split["cases"]] == [
        ["scan"], ["scan"], ["preview"], ["not-run", "scan"], ["assembly"]]
    print("BM02b separate", 5, 0, flush=True)

    def hazards(doc, dest):
        b1, b2, b3, b4, b5 = doc["cases"]
        b1["rows"][0].update(original=None, relation="unknown")
        b2["identification"]["offset"] = 0
        b3["rows"][0]["offset"] += 1
        b4["rows"][0]["original"] = "elsewhere/wrong"
        b4["rows"][1]["status"] = "deleted"
        b4["rows"].append(b4["rows"][2].copy())
        put(dest/"B04-0004.bin", (dest/"B04-0003.bin").read_bytes())
        b5["identification"]["slots"].reverse()

    flagged = compare(before, change("signals", hazards))
    assert flagged["total"]["review"] == 5
    labels = [{item["change"] for item in c["review"]} for c in flagged["cases"]]
    assert labels[0] == {"name-evidence"} and flagged["cases"][0]["success"] == [True, True]
    assert "identification" in labels[1] and "identification" in labels[4]
    assert "unmapped_whole" in labels[2]
    assert {"wrong_path", "wrong_status", "extra"} <= labels[3]
    print("BM02b review", len(labels), flagged["total"]["retained"], flagged["total"]["lost"], flush=True)
    assert compare(before, after) == clean
    print("BM02b sealed originals unchanged", flush=True)


if __name__ == "__main__":
    require_lab()
    with TemporaryDirectory() as td:
        exercise(Path(td).resolve(), Path(sys.argv[1]).resolve(strict=True))

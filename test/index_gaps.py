"""IO02d. Measure gap map conflicts and compatible reuse on ordinary files."""
from collections import Counter
from copy import deepcopy
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from capture import authorized
from capture_scope import wrong
from fsranges import fingerprint
from index_volume import traced
from memberchecks import image
from restart import Job
from source_rate import fixture, SEARCH
from storage import striped
from trace_reads import complete_copy
from xfsdevices import require_lab


class Flat(Job):
    def plan(self, *opts):
        paths = [] if "--list-only" in opts or "--report-only" in opts else ["--output", self.out]
        req = json.loads(self.spec.read_text())
        p = cli(self.exe, "plan", "--source", req["path"], "--work", self.work, *paths, *self.args, *opts)
        (self.root/(p["id"]+".json")).write_text(json.dumps(p))
        return p


def measure(exe, root, spec, flags, output, mode, previous, size):
    flat = "path" in spec
    job = (Flat if flat else Job)(exe, None, root, spec, flags)
    base = "--list-only" if mode == "fs" else "--report-only"
    limits = {Path(spec["path"]): [(0, spec["size"])]} if flat else authorized(spec)
    logical = size-4096

    def make(case, *opts):
        spec_ = deepcopy(spec)
        gaps = []
        if case in ("logical", "moved", "split", "longer"):
            start = logical+(case == "moved")
            if case == "split":
                gaps = ["--gap", f"{start+1}:2", "--gap", f"{start}:1"]
            else:
                gaps = ["--gap", f"{start}:{3+(case=='longer')}"]
        elif case in ("physical", "other", "reverse"):
            members = spec_["members"]
            m = members[int(case == "other")]
            # Within the grant, before the payload slice. Fingerprinting
            # the selected bytes alone would miss this declaration change.
            at = m["read"]["offset"]+11
            m["gaps"] = [dict(offset=at, length=3)]
            if case == "reverse":
                m["gaps"] = [dict(offset=at+2, length=1), dict(offset=at, length=2)]
                members.reverse()
        else:
            assert case == "none"
        job.spec.write_text(json.dumps(spec_))
        return job.plan(*gaps, *opts)

    sources = {}
    for name in (("none", "logical") if flat else ("none", "logical", "physical")):
        p = make(name, base, "--save-index")
        key = job.call("run", p)["index_id"]
        sources[name] = p, key, job.preserve(p)
    assert len({x[1] for x in sources.values()}) == len(sources)
    changes = [("none", "logical"), ("logical", "none"), ("logical", "moved"), ("logical", "longer")]
    if not flat:
        changes += [("none", "physical"), ("physical", "other"), ("physical", "none"),
                    ("logical", "physical"), ("physical", "logical")]
    spent = []
    for i, (name, request) in enumerate(changes):
        p = make(request, "--from-index", sources[name][1])
        spent.append(wrong(job, p, root/f"change-{i}", limits, not previous))
    controls = []
    # An ID with a stale seal cannot trigger the fast refusal.
    key = sources["logical"][1]
    stale = key[:-1]+("0" if key[-1] != "0" else "1")
    p = make("none", "--from-index", stale)
    controls.append(wrong(job, p, root/"stale", limits, False))
    for name, (_, key, saved) in sources.items():
        case = dict(logical="split", physical="reverse").get(name, name)
        p = make(case, "--from-index", key)
        assert make(name, "--from-index", key) == p
        status, summary, reads = traced(job, p, root/name, limits)
        assert status == 0 and reads > 0 and summary["reused_index"] == key
        assert Counter(job.files(p, job.report(p))) == Counter(output)
        controls.append((summary["read_bytes"], reads))
    for p, _, saved in sources.values():
        assert job.preserve(p) == saved
    return spent, controls


def trial(exe, old, mode):
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        if mode == "carving":
            raw, outputs = fixture()
            args = SEARCH
        else:
            raw, stream = image(root)
            outputs = [stream]
            args = ("--driver", "ext4")
            if mode == "mixed":
                args += ("--driver", "lucene")
        path = root/"source"
        path.write_bytes(raw)
        path.chmod(0o400)
        group = striped(root, raw, 64 << 10, 2)
        stamp = fingerprint(group)
        for tag, source in (("file", dict(path=str(path), size=len(raw))), ("stripe", group)):
            current, same = measure(exe, root/(tag+"-current"), source, args, outputs, mode, False, len(raw))
            assert all(item == (0, 0) for item in current)
            if old:
                earlier, checks = measure(old, root/(tag+"-prior"), source, args, outputs, mode, True, len(raw))
                assert len(earlier) == len(current) and checks == same
                assert all(n > 0 and count > 0 for n, count in earlier)
                print("gap-map-pair", mode, tag, *map(sum, zip(*earlier, strict=True)), 0, 0, flush=True)
            print("IO02d", mode, tag, len(current), len(same), 0, 0, flush=True)
            assert fingerprint(group) == stamp and path.read_bytes() == raw


if __name__ == "__main__":
    require_lab()
    paths = [Path(s).resolve(strict=True) for s in sys.argv[1:]]
    for kind in ("fs", "carving", "mixed"):
        complete_copy(lambda: trial(paths[0], paths[1] if len(paths)>1 else None, kind))

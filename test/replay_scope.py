"""IO02b. Observe every physical read on wrong branches and ordinary controls."""
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from active import Origin, METHOD
from fsranges import fingerprint
from index_volume import reject, traced
from replay_point import at, deletions, verify
from restart import Job, encoded
from storage import striped
from trace_reads import complete_copy
from xfsdevices import require_lab


class Direct(Job):
    def plan(self, *opts):
        target = [] if "--list-only" in opts else ["--output", self.out]
        p = cli(self.exe, "plan", "--source", self.source, "--work", self.work, *target, *self.args, *opts)
        (self.root/(p["id"]+".json")).write_text(json.dumps(p))
        return p


def measure(exe, root, spec, limits, src, points, previous):
    direct = len(limits) == 1
    job = (Direct if direct else Job)(exe, None, root/"job", spec, ("--driver","ext4"))
    if direct:
        job.source, = limits
    before = fingerprint(spec)
    keys = {}
    snapshots = []
    for seq in (points[1], points[2], None):
        mode = at(seq) if seq is not None else METHOD
        base = job.plan(*mode, "--list-only", "--save-index")
        keys[seq] = job.call("run", base)["index_id"]
        snapshots.append((base, job.preserve(base)))
    first, second = points[1:3]
    totals = {}
    for name, old, new in (("advance", first, second), ("earlier", second, first),
                           ("latest", second, None), ("pin", None, second)):
        mode = at(new) if new is not None else METHOD
        p = job.plan(*mode, "--from-index", keys[old])
        totals[name] = reject(job, p, root/name, limits, not previous, label="IO02b")

    # Conflicting request, invalid seal. The hint alone cannot justify an
    # early refusal. Independently check an inconsistent saved inventory.
    key = keys[first]
    stale = key[:-1] + ("0" if key[-1] != "0" else "1")
    bad = job.plan(*at(second), "--from-index", stale)
    totals["stale"] = reject(job, bad, root/"stale", limits, False)
    record = job.work/("job-"+snapshots[0][0]["id"])/"state.json"
    original = record.read_bytes()
    data = json.loads(original)
    assert data["digest"] == digest(encoded(data["body"]))
    data["body"]["source_digest"] = "a"*64
    data["digest"] = digest(encoded(data["body"]))
    try:
        record.write_bytes(encoded(data))
        bad = job.plan(*at(points[3]), "--from-index", key)
        totals["record"] = reject(job, bad, root/"record", limits, False)
    finally:
        record.write_bytes(original)

    # A different method still follows normal validation.
    bad = job.plan(*at(second, "replay-empty"), "--from-index", key)
    totals["method"] = reject(job, bad, root/"method", limits, False)
    for i, seq in enumerate((first, second), 1):
        p = job.plan(*at(seq), "--from-index", keys[seq])
        code, summary, calls = traced(job, p, root/("ok"+str(i)), limits)
        assert code == 0 and summary["reused_index"] == keys[seq]
        assert summary["read_bytes"] > 0 and calls > 0
        r = job.report(p)
        verify(src, seq, i, r, job.files(p, r))
        totals["ok"+str(i)] = summary["read_bytes"], calls
    for p, saved in snapshots:
        assert job.preserve(p) == saved
    assert before == fingerprint(spec)
    return totals


def attempt(exe, previous, width):
    src = Origin(4096)
    points = deletions(src)
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        if width == 1:
            path = root/"source"
            path.write_bytes(src.image)
            path.chmod(0o400)
            spec = dict(members=[dict(id="data", path=str(path))], target="data")
            limits = {path:[(0, len(src.image))]}
        else:
            spec = striped(root, src.image, 64<<10, width)
            limits = {root/f"disk-{i}":[(154+2*i, (root/f"disk-{i}").stat().st_size-4)] for i in range(width)}
        current = measure(exe, root/"current", spec, limits, src, points, False)
        conflicts = ("advance", "earlier", "latest", "pin")
        assert all(current[k] == (0,0) for k in conflicts)
        if previous:
            prior = measure(previous, root/"before", spec, limits, src, points, True)
            assert prior.keys() == current.keys()
            for tag, old in prior.items():
                if tag in conflicts:
                    assert old[0] == len(src.image) and old[1] > 0, old
                else:
                    assert old == current[tag], (tag, old, current[tag])
                print("replay-pair", width, tag, *old, *current[tag])
        print("IO02b scope", width, "4 denied reads 0 controls 5")


if __name__ == "__main__":
    require_lab()
    args = [Path(arg).resolve() for arg in sys.argv[1:]]
    for width in (1,4):
        complete_copy(lambda: attempt(args[0], args[1] if len(args)>1 else None, width))

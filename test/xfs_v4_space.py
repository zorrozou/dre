"""IX02e. Compare the isolated current V4 allocation query with xfs_db."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from allocation import as_blocks, checked
from ext4 import tool
from restart import Job
from storage import striped
from trace_reads import audit, complete_copy, records, trace
from xfsbackup import field
from xfsdevices import require_lab, write_at
from xfsv4 import Classic

METHOD = ("--method", "v4-primary")
FLAGS = ("--driver", "xfs", *METHOD)
TAG = "IX02e"


def reference(image, sample):
    # xfs_db freesp includes the active AGFL. Independently mark those
    # positions as metadata, never as free file space.
    x, b, sec, step = sample.raw, sample.block, sample.sector, sample.stride
    ranges = tool("xfs_db", "-f", "-r", "-c", "freesp -d", image).decode().splitlines()
    assert ranges[0].split() == ["agno","agbno","len"]
    expected = ["used"]*(len(x)//b)
    for row in ranges[1:]:
        if row.lstrip().startswith("from"):
            break
        group, start, count = map(int, row.split())
        a = group*(step//b)+start
        assert count > 0 and (a+count)*b <= len(x) and expected[a:a+count] == ["used"]*count
        expected[a:a+count] = ["free"]*count
    else:
        raise AssertionError("incomplete freesp output")
    reserved = set()
    windows = []
    for i in range(sample.groups):
        origin = i*step
        p = origin//b
        windows.append((origin, origin+4*sec))
        reserved.update(range(p,p+(4*sec+b-1)//b))
        agf = origin+sec
        start, length = field(x,agf+40), field(x,agf+48)
        for j in range(length):
            position = origin+3*sec+4*((start+j)%(sec//4))
            k = p+field(x,position)
            assert expected[k] == "free"
            expected[k] = "used"
            reserved.add(k)
        assert expected[p:p+step//b].count("free") == field(x,agf+52)
        for at,key in ((agf+16,8), (agf+20,8), (origin+2*sec+20,4)):
            root = origin+field(x,at)*b
            windows.append((root,root+b))
            reserved.add(root//b)
            depth = field(x,root+4,2)
            assert depth in (0,1)
            if depth == 1:
                pointers = root+16+(b-16)//(key+4)*key
                for j in range(field(x,root+6,2)):
                    child = origin+field(x,pointers+j*4)*b
                    windows.append((child,child+b))
                    reserved.add(child//b)
    log = sample.log*(step//b)+field(x,48,8)%(1<<x[124])
    reserved.update(range(log, log+field(x,96)))
    for ino, (parent, _, _, _) in sample.want.items():
        for n in (ino,parent):
            offset = (n>>sample.shift)*step+(n%(1<<sample.shift))*field(x,104,2)
            reserved.add(offset//b)
    merged = []
    for left,right in sorted(windows):
        if merged and merged[-1][1] == left:
            merged[-1] = (merged[-1][0],right)
        else:
            assert not merged or merged[-1][1] < left
            merged.append((left,right))
    return expected, reserved, merged


def query(exe, path, lo, size, flags=FLAGS, extra=(), windows=None, limit=1<<20):
    with TemporaryDirectory() as tmp:
        where = Path(tmp)
        out, work = where/"out",where/"work"
        out.mkdir()
        work.mkdir()
        p = cli(exe, "plan", "--source", path, "--work", work, "--output", out, *flags,
                "--inspect-allocation", f"{lo}:{size}", "--max-read", 8<<20, *extra)
        if flags == FLAGS:
            assert p["request"]["methods"] == ["xfs.v4-primary"]
        plan = where/"plan.json"
        plan.write_text(json.dumps(p))
        if windows is None:
            summary = cli(exe, "run", "--plan", plan, "--approve", p["id"])
        else:
            r = trace(exe,where,plan,p["id"],[path])
            assert r.returncode == 0, r.stderr[-155:]
            summary = json.loads(r.stdout)
            total, calls = audit(list(records(where)), windows, summary["read_bytes"], 0)
            print("V4 mapped reads", total, calls, flush=True)
        r = cli(exe, "query", "--job", p["id"], "--work", work)
        assert r["summary"] == summary and not list(out.iterdir())
        a = checked(r,"xfs",lo,size)
        assert not a.get("history") and not a.get("prior") and summary["read_bytes"] < limit
        again = cli(exe,"resume","--plan",plan,"--approve",p["id"])
        assert again["read_bytes"] == 2*summary["read_bytes"] and not list(out.iterdir())
        assert cli(exe,"query","--job",p["id"],"--work",work)["allocation"] == a
        return a


def positive(exe, path, sample):
    x,b = sample.raw,sample.block
    expected, reserved, windows = reference(path,sample)
    a = complete_copy(lambda: query(exe,path,0,len(x),windows=windows))
    assert a["status"] == "completed" and as_blocks(a,b) == expected
    held = set()
    for s in a["segments"]:
        refs = s.get("references",[])
        assert len(refs) == 1 and not s.get("unconfirmed")
        e = a["evidence"][refs[0]]
        assert e["confirmed"] and e["source"].startswith("XFS V4 AG ")
        if s["allocation"] == "reserved":
            held.update(range(s["offset"]//b,(s["offset"]+s["length"])//b))
        if s["allocation"] == "free":
            assert "ABTB and ABTC agree" in e["source"]
    assert not reserved-held
    for _, kind, data, at in sample.want.values():
        if not data:
            continue
        end = (at+len(data)-1)//b+1
        assert expected[at//b:end] == (["used"] if kind=="live" else ["free"])*(end-at//b)
        assert not held.intersection(range(at//b,end))
    # Clip on both sides of a boundary, including parts of blocks.
    lo = sample.stride-3
    z = query(exe,path,lo,3+b+7)
    assert z["segments"][0]["length"] == 3 and z["segments"][-1]["allocation"] == "reserved"
    assert a == query(exe,path,0,len(x),flags=("--driver","xfs","--method","xfs.v4-primary"))
    print(TAG, "oracle", sample.name, len(expected), len(sample.want), flush=True)
    return a


def controls(exe, path, sample, a, prior):
    x, b, sec, step = sample.raw, sample.block, sample.sector, sample.stride
    prefix = ("--source", path, "--inspect-allocation", f"0:{len(x)}")
    rejected = [("--driver","xfs","--method",name) for name in
                ("standard","v4","backup","surviving-groups","truncated","current")]
    rejected.extend([(*FLAGS,*METHOD),(*FLAGS,"--allocation-history"),(*FLAGS,"--include-live"),
                     (*FLAGS,"--allocation-member","not-data"),("--driver","ntfs","--method","root-index")])
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        for idx, args in enumerate(rejected):
            wd, out = root/str(idx), root/("out"+str(idx))
            wd.mkdir()
            out.mkdir()
            cli(exe,"plan",*prefix,*args,"--work",wd,"--output",out,fail=True)
            assert not list(wd.iterdir()) and not list(out.iterdir())
        for mode in ("v4","v4-primary"):
            mixed = ("--source", path, "--work",wd,"--output",out,"--driver","xfs","--method",mode,"--driver","lucene")
            cli(exe,"plan",*mixed)
            cli(exe,"plan",*mixed,"--free-carves-only",fail=True)
        assert not list(wd.iterdir()) and not list(out.iterdir())
        print(TAG,"scope",2,flush=True)
        if prior:
            cli(prior,"plan",*prefix,*FLAGS,"--work",wd,"--output",out,fail=True)
            print("V4 allocation prior denied",flush=True)
    # A method is never selected merely because the first sector is V4.
    assert query(exe,path,0,len(x),flags=("--driver","xfs"))["unknown_bytes"] == len(x)
    assert query(exe,path,0,len(x),extra=("--gap",f"{step+sec}:1"))["unknown_bytes"] == len(x)
    agf, agi = step+sec, step+2*sec
    first = step+field(x,agf+16)*b
    second = step+field(x,agf+20)*b
    child = step+field(x,second+16+(b-16)//12*8)*b
    freelist = step+3*sec+field(x,agf+40)*4
    def outside(r):
        return [s | {"references":[]} for s in r["segments"]
                if s["offset"] < step or s["offset"] >= 2*step]
    n = 0
    def isolated(extra=()):
        nonlocal n
        report = query(exe,path,0,len(x),extra=extra)
        assert report["status"] == "partial" and report["unknown_bytes"] == step
        assert outside(report) == outside(a)
        item, = [s for s in report["segments"] if s["allocation"] == "unknown"]
        assert item["offset"] == step and item["length"] == step
        ev, = [e for e in report["evidence"] if not e["confirmed"]]
        assert "AG 1" in ev["source"]
        n += 1
    for at in (child+7, first+15, step+3*sec+1, step+field(x,agi+20)*b+127):
        isolated(("--gap",f"{at}:1"))
    for at, body in [(first+19,bytes([x[first+19]^1])),(child+27,bytes([x[child+27]^1])),
                     (agf+52,bytes([x[agf+52]^1])),(agi+28,bytes([x[agi+28]^1])),
                     (freelist,x[agf+16:agf+20])]:
        try:
            write_at(path,at,body)
            isolated()
        finally:
            write_at(path,at,x[at:at+len(body)])
    assert query(exe,path,0,len(x)) == a
    assert path.read_bytes() == x
    print(TAG,"faults",len(rejected),n,2,flush=True)


def restart(exe, worker, s, a, root):
    lead = 513
    volume = bytes(lead)+s.raw+bytes(-(lead+len(s.raw))%(4<<20))
    spec = striped(root,volume,1<<20,4)
    args = (*FLAGS,"--read",f"{lead}:{len(s.raw)}","--inspect-allocation",f"0:{len(s.raw)}")
    for stage in ("created","done"):
        j = Job(exe,worker,root/stage,spec,args)
        p = j.plan()
        j.stop(p,stage)
        for _ in range(2):
            j.call("resume",p)
            report = j.report(p)
            actual = checked(report,"xfs",0,len(s.raw))
            assert actual["segments"] == a["segments"]
            assert actual["evidence"] == a["evidence"] and not list(j.out.iterdir())
    print(TAG,"restart",4,lead,2,flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None
    for mode in ("mid","large","small"):
        s = Classic("xfs-groups-v4-tree-"+mode)
        with TemporaryDirectory() as tmp:
            path = Path(tmp)/"input"
            path.write_bytes(s.raw)
            path.chmod(0o400)
            a = positive(exe,path,s)
            if mode=="mid":
                controls(exe,path,s,a,prior)
                if os.getenv("DRE_RESTART_TEST"):
                    restart(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),s,a,Path(tmp))
            assert path.read_bytes() == s.raw
        del s

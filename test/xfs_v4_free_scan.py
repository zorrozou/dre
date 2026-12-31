"""FC07a.5. Linux XFS V4 discovery, independent claims and bounded reads."""
import copy
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory
import sys

from acceptance import cli, digest
from restart import Job, encoded, snapshot
from storage import striped
from partitions import make_table
from xfs_v4_free import ARGS, fixture, validate
from xfsv4 import Classic
from xfs_v4_ranges import MODE, make_input, free_extents
from xfsbackup import field
from xfsdevices import require_lab, write_at

FLAG = ("--scan-confirmed-free",)
FAST = MODE + FLAG
TAG = "FC07a.5"
M = 1 << 20


def document(path, *gaps):
    member = dict(id="data", path=str(path))
    if gaps:
        member["gaps"] = [dict(offset=i, length=n) for i,n in gaps]
    return dict(members=[member], views=[], target="data")


def stats(j,p,s):
    d = cli(j.exe,"query","--work",j.work,"--job",p["id"],"--stats")
    assert d.get("free_scan")==s.get("free_scan")
    if "free_scan" not in s:
        return
    z = s["free_scan"]
    assert z["free_bytes"]+z["occupied_bytes"]+z["unknown_bytes"]==z["length"]
    assert z["eligible_bytes"]+z["skipped_bytes"]==s["scanned"]
    assert s["scanned"]+s["unscanned"]==z["length"]
    assert sum(z[k+"_read_bytes"] for k in ("initial","map","search"))<=s["read_bytes"]
    assert len(bytes.fromhex(z["evidence_sha256"]))==32


def verify(j,p,hits,shift=0,report=False,ordinary=False,partial=False):
    r = j.report(p)
    s = r["summary"]
    assert s["status"]==("partial" if partial else "completed"),s
    stats(j,p,s)
    assert ordinary==("free_scan" not in s)
    if not ordinary:
        a = s["free_scan"]
        assert a["offset"]==shift and a["eligible_bytes"]==a["free_bytes"]
        assert a["skipped_bytes"]==a["occupied_bytes"] and a["unknown_bytes"]==0
        assert a["map_read_bytes"]>0 and 0<a["search_read_bytes"]<=a["free_bytes"]+4096
    want = {k for k,(_,state) in hits.items() if ordinary or state!="used"}
    assert len(want)==s["candidates"]==len(r["candidates"])
    for c in r["candidates"]:
        at = c["region"]["offset"]-shift
        want.remove(at)
        data,state = hits[at]
        assert c["carve_space"]["state"]==state and c["region"]["length"]==len(data)
        if state!="free":
            assert c["disposition"]=="withheld"
            assert not any(x["candidate_id"]==c["id"] for x in r.get("receipts") or [])
    assert not want
    data, = [b for b,k in hits.values() if k=="free"]
    if report:
        assert not r.get("receipts") and not snapshot(j.out)
    else:
        assert j.files(p,r)==[data] and s["delivered"]==1 and s["written"]==len(data)
    return s


def failed(j,p):
    j.call("run",p,fail=True)
    r = j.report(p)
    assert r["summary"]["status"]=="budget_exhausted" and not r.get("receipts") and not snapshot(j.out)
    return r["summary"]


def options(exe,root,doc):
    bad = [("--driver","lucene"),MODE[:6],("--driver","xfs","--driver","lucene","--free-carves-only","--method","current"),
           ("--driver","ext4","--driver","lucene","--free-carves-only","--method","normal")]
    for opt in (("--scan-with-hash",),("--scan-shards",2),("--max-scan-seconds",5),("--save-index",),
                ("--save-index","--track-batches"),("--scan-block",1),("--max-size",1024),
                ("--driver","text"),("--driver","tar"),("--scan-workers",17)):
        bad.append(MODE+opt)
    bad.append(MODE+("--scan-workers",4,"--max-scan-seconds",2))
    j = Job(exe,None,root/"options",doc,())
    for opts in bad:
        cli(exe,"plan","--work",j.work,"--storage",j.spec,"--report-only",*opts,*FLAG,fail=True)
    assert not snapshot(j.work) and not snapshot(j.out)
    v5 = Job(exe,None,root/"v5",doc,("--driver","xfs","--driver","lucene","--free-carves-only",*FLAG))
    plan = v5.plan()
    v5.call("run",plan,fail=True)
    assert not snapshot(v5.out)
    print(TAG,"refused",len(bad))


def budgets(exe,root,path,hits):
    # A limit between the two measured totals lets only the scoped scan finish.
    limited = MODE[:-1]+(900000000,)
    j = Job(exe,None,root/"short",document(path),limited)
    failed(j,j.plan())
    j = Job(exe,None,root/"bounded",document(path),limited+FLAG)
    p = j.plan()
    j.call("run",p)
    assert verify(j,p,hits)["read_bytes"]<limited[-1]
    at, = [k for k,(_,state) in hits.items() if state=="used"]
    # Plant marker noise in the same used data block, never in metadata.
    offset = at+128
    noise = hits[at][0][:4]*160
    with path.open("rb") as f:
        f.seek(offset)
        old=f.read(len(noise))
    assert not any(old)
    try:
        write_at(path,offset,noise)
        opts = MODE+("--max-candidates",16)
        j = Job(exe,None,root/"dense",document(path),opts)
        failed(j,j.plan())
        j = Job(exe,None,root/"sparse",document(path),opts+FLAG)
        p = j.plan()
        j.call("run",p)
        verify(j,p,hits)
    finally:
        write_at(path,offset,old)
    print(TAG,"budgets",limited[-1],160,16,2)


def missing(exe,root,path,hits):
    raw = path.read_bytes()
    step,sec = field(raw,4)*field(raw,84),field(raw,102,2)
    critical = step+field(raw,step+sec+16)*field(raw,4)+9
    j = Job(exe,None,root/"critical",document(path,(critical,1)),FAST)
    p = j.plan()
    j.call("run",p)
    for i in range(2):
        if i:
            j.call("resume",p)
        r = j.report(p)
        s = r["summary"]
        stats(j,p,s)
        a = s["free_scan"]
        assert a["unknown_bytes"]==a["skipped_bytes"]==len(raw) and a["search_read_bytes"]==a["free_bytes"]==0
        assert s["status"]=="partial" and not r.get("receipts") and not r["candidates"] and not snapshot(j.out)
        assert s["gaps"]==[dict(offset=critical,length=1)]
    # One gap on either side of the mask, away from any real signature.
    free = next(k for k,(_,state) in hits.items() if state=="free")+160
    used = next(k for k,(_,state) in hits.items() if state=="used")+160
    j = Job(exe,None,root/"gap",document(path,(used,7),(free,11)),FAST)
    p = j.plan()
    for action in ("run","resume"):
        j.call(action,p)
        s = verify(j,p,hits,partial=True)
        assert s["gaps"]==[dict(offset=used,length=7),dict(offset=free,length=11)]
        assert s["free_scan"]["initial_read_bytes"]==len(raw)-18
    print(TAG,"missing",3,len(raw),0,2)


def replay_checks(j,p,used):
    # Only edit a disposable job. Keep the execution grant unchanged and
    # rebuild the wrapper checksum to reach the internal consistency checks.
    file = j.work/("job-"+p["id"])/"state.json"
    original = file.read_bytes()
    env = json.loads(original)
    assert digest(encoded(env["body"]))==env["digest"]
    files = snapshot(j.out)
    assert len(files)==1
    def replace(body):
        doc = dict(env,body=body,digest=digest(encoded(body)))
        file.write_bytes(encoded(doc))

    wrong = dict(offset=1,length=0,free_bytes=-1,occupied_bytes=-1,unknown_bytes=-1,free_runs=0,observations=0,
                 eligible_bytes=0,skipped_bytes=0,search_read_bytes=-1,map_read_bytes=-1,
                 initial_read_bytes=1<<62,evidence_sha256="short")
    offline = [("free",k,v) for k,v in wrong.items()]
    offline.extend([("summary","free_scan",None),("summary","scanned",7),("summary","unscanned",1),
                    ("body","checked",0),("body","phase","other"),("body","cursor",3),
                    ("summary","gaps",[dict(offset=0,length=0)]),("group","name","other")])
    try:
        for name,k,v in offline:
            body = copy.deepcopy(env["body"])
            s = body["report"]["summary"]
            targets = dict(free=s["free_scan"],summary=s,body=body,group=body["markers"]["groups"][0])
            targets[name][k] = v
            replace(body)
            try:
                cli(j.exe,"query","--work",j.work,"--job",p["id"],fail=True)
            except RuntimeError as ex:
                raise AssertionError((name,k,v)) from ex
        # Well-formed reports can only be reconciled with the map online.
        for kind in ("digest","used","extra-gap","counts","fake-source-gap"):
            body = copy.deepcopy(env["body"])
            s = body["report"]["summary"]
            z = s["free_scan"]
            if kind=="digest":
                z["evidence_sha256"]="0"*64
            elif kind=="used":
                a = body["markers"]["groups"][0]["headers"]
                assert used<a[0]
                a[0] = used
            elif kind=="extra-gap":
                body["markers"]["gaps"]=[dict(offset=used,length=1)]
            elif kind=="counts":
                z["observations"]+=1
            else:
                s["gaps"]=[dict(offset=used,length=1)]
            replace(body)
            j.report(p)
            j.call("resume",p,fail=True)
            assert snapshot(j.out)==files
    finally:
        file.write_bytes(original)
    j.call("resume",p)
    assert snapshot(j.out)==files
    print(TAG,"rejected",len(offline),5)


def restart(exe,worker,root,path,hits,ref):
    shift = 513
    raw = path.read_bytes()
    volume = bytes(shift)+raw+bytes(-(shift+len(raw))%(4*M))
    spec = striped(root,volume,M,4)
    del volume
    args = FAST+("--read",f"{shift}:{len(raw)}","--scan-workers",4)
    for stage in ("created","batch","validated","intent","published","done"):
        j = Job(exe,worker,root/("restart-"+stage),spec,args)
        p = j.plan()
        before = j.stop(p,stage,second=stage=="batch")
        s = before["summary"]
        stats(j,p,s)
        a = s["free_scan"]
        assert a["offset"]==shift and a["evidence_sha256"]==ref["evidence_sha256"]
        if stage=="created":
            assert s["scanned"]==a["search_read_bytes"]==0
        if stage=="batch":
            assert 0<s["scanned"]<len(raw) and 0<a["eligible_bytes"]<s["scanned"]
            want=sum(max(0,min(s["scanned"]-at,n)) for at,n in free_extents(raw,path))
            assert want==a["eligible_bytes"]
        files = None
        for _ in range(2):
            j.call("resume",p)
            s = verify(j,p,hits,shift=shift)
            assert s["free_scan"]==dict(ref,offset=shift)
            if files is not None:
                assert files==snapshot(j.out)
            files = snapshot(j.out)
    print(TAG,"restart",4,shift,6,2,1)


def other_formats(exe,root):
    # Include independent PDF versions, ordinary files, and known current
    # and historical ownership. Add a second plan on an actual MBR slice.
    s = Classic("xfs-groups-v4-tree-mid")
    path = root/"other"
    hits,_ = fixture(s,path)
    full = path.read_bytes()
    kept = {at:v for at,v in hits.items() if v[2] in ("free","claimed")}
    assert len(hits)-len(kept)==2
    disk,table = make_table(512,"dos",f"start=2048,size={len(full)//512},type=83\n",len(full)+2*M)
    assert table[0]["start"]*512==M and table[0]["size"]*512==len(full)
    disk[M:M+len(full)] = full
    other = root/"dos"
    other.write_bytes(disk)
    other.chmod(0o400)
    saved = digest(disk)
    del disk
    for i,(image,shift,args) in enumerate(((path,0,()),(other,M,("--partition",1)))):
        j = Job(exe,None,root/("mix-"+str(i)),document(image),ARGS+FLAG+("--scan-workers",3)+args)
        p = j.plan()
        for action in ("run","resume"):
            j.call(action,p)
            r = validate(j,p,{k+shift:v for k,v in kept.items()})
            stats(j,p,r["summary"])
            z = r["summary"]["free_scan"]
            assert (z["offset"],z["length"])==(shift,len(full))
            assert len(r["candidates"])==7 and len(r["receipts"])==4
    j = Job(exe,None,root/"absent",document(other),ARGS+FLAG+("--partition",2))
    p = j.plan()
    for action in ("run","resume"):
        j.call(action,p)
        r = j.report(p)
        assert not r["layout"].get("selected") and not r["summary"].get("free_scan")
        assert not r.get("receipts") and not snapshot(j.out)
    assert digest(other.read_bytes())==saved and path.read_bytes()==full
    print(TAG,"formats",3,2,7,4,M,1)


def check(exe,prior,worker,root):
    path,hits,original = make_input(root)
    doc = document(path)
    options(exe,root,doc)
    ref = None
    control = None
    for mode,args in (("normal",MODE),("fast",FAST),("parallel",FAST+("--scan-workers",4)),("info",FAST)):
        j = Job(exe,worker,root/mode,doc,args)
        p = j.plan(*(["--report-only"] if mode=="info" else []))
        assert ("+free-scan/1" in p["algorithm"])==(mode!="normal")
        if prior and mode=="fast":
            cli(prior,"run","--plan",j.root/(p["id"]+".json"),"--approve",p["id"],fail=True)
            assert not snapshot(j.work) and not snapshot(j.out)
        j.call("run",p)
        s = verify(j,p,hits,report=mode=="info",ordinary=mode=="normal")
        if mode=="normal":
            control = s["read_bytes"]
            if prior:
                old = Job(prior,None,root/"prior",doc,MODE)
                op = old.plan()
                old.call("run",op)
                assert verify(old,op,hits,ordinary=True)["read_bytes"]==control
                print("V4 free search prior default",control)
            continue
        a = s["free_scan"]
        if mode=="fast":
            ref = a
            replay_checks(j,p,next(k for k,(_,state) in hits.items() if state=="used"))
            free = free_extents(path.read_bytes(),path)
            assert len(free)==a["free_runs"] and sum(n for _,n in free)==a["free_bytes"]
            assert a["initial_read_bytes"]==a["length"] and not s.get("gaps")
            assert a["free_bytes"]<a["search_read_bytes"] and control-s["read_bytes"]>90*M
            print("V4 free search reads",control,s["read_bytes"],a["initial_read_bytes"],a["map_read_bytes"],a["search_read_bytes"])
        else:
            assert a==ref
        j.call("resume",p)
        assert verify(j,p,hits,report=mode=="info")["free_scan"]==ref
    print(TAG,"disk",ref["free_runs"],ref["free_bytes"],3,2,1,100)
    budgets(exe,root,path,hits)
    missing(exe,root,path,hits)
    if worker:
        restart(exe,worker,root,path,hits,ref)
    assert digest(path.read_bytes())==original
    other_formats(exe,root)


if __name__=="__main__":
    require_lab()
    with TemporaryDirectory() as td:
        check(Path(sys.argv[1]).resolve(strict=True),Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None,
              Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True) if os.environ.get("DRE_RESTART_TEST") else None,Path(td))

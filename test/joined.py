"""CP02f. Adjacency does not erase a gap or imply whole-file recovery."""
from copy import deepcopy
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from copylimit import files,pair
from ntmixed import make,positions
from preview import Pair
from queryreports import audit
from receiptcheck import review
from restart import Job,snapshot
from samples import stats,sample,extract

JOIN="--join-fragments"
PART="--allow-partial"
N=65536


def test(exe,worker,root):
    raw,known,listing,mapping=make(4096)
    _,_,physical,_=positions(raw,known,listing,mapping)
    target=known["s16"]
    blocks=physical["s16"]
    start=blocks[0]+1
    cut=blocks[32]+89
    j=Pair(exe,root,raw)
    common=("--driver","ntfs","--include-live","--gap",f"{start}:1","--gap",f"{cut}:1")
    listed=j.plan(*common,"--list-only","--save-index")
    before=j.run(listed)
    key,=[x["id"] for x in before["candidates"] if x["file"]["key"].get("stream")=="s16"]
    scope=(*common,"--candidate",key)
    options=(*scope,PART)
    previous=j.plan(*options)
    p=j.plan(*options,JOIN,"--jobs",4,"--max-checkpoint-bytes",16<<20)
    assert p["request"]["join_fragments"] and "+join-fragments/1" in p["algorithm"]
    assert "join_fragments" not in previous["request"] and "+join-fragments" not in previous["algorithm"]
    for opts in ((),("--list-only",PART),(PART,"--match-sha256",digest(target))):
        j.plan(*common,JOIN,*opts,fail=True)
    for adding,plan in ((True,previous),(False,p)):
        changed=deepcopy(plan)
        changed["request"]["join_fragments"]=adding
        j.run(changed,fail=True)
    assert not list(j.target.iterdir())
    before_parts=j.run(previous)
    merged=j.run(p)
    assert merged["candidates"]==before_parts["candidates"]
    assert len(before_parts["receipts"])==4 and len(merged["receipts"])==2
    folder=j.target/("job-"+p["id"])
    full=files(folder,merged)
    want=[(N,target[N:2*N+89]),(2*N+90,target[2*N+90:])]
    assert [(a["logical"]["offset"],b) for a,b in full]==want
    assert all(a["candidate_id"]==key and a["file"].endswith(".part") for a,b in full)
    assert review(j,p)["all_verified"]
    a,rows=audit(exe,j.ref(p))
    assert a["receipts"]==2 and a["whole"]==0 and rows[0]["grade"]=="partial"
    difference=cli(exe,"query",*j.ref(p),"--compare",previous["id"])["counts"]
    assert difference["bytes"]["added"]==difference["bytes"]["removed"]==0
    assert difference["bytes"]["overlap_unchecked"]==len(target)-N-1
    assert difference["before"]["receipts"]==4 and difference["after"]["receipts"]==2
    stable=snapshot(folder)
    assert j.run(p,"resume")["receipts"]==merged["receipts"] and snapshot(folder)==stable
    # An index can be consumed under either packaging choice. Issued
    # receipt names and the current output policy still depend on its grant.
    for join in (False,True):
        q=j.plan(*options,"--from-index",before["summary"]["index_id"],*([JOIN] if join else []))
        r=j.run(q)
        assert r["summary"]["reused_index"]==before["summary"]["index_id"]
        assert r["receipts"]==(merged if join else before_parts)["receipts"]
    saved=j.run(j.plan(*common,PART,JOIN,"--save-index"))
    r=j.run(j.plan(*options,"--from-index",saved["summary"]["index_id"]))
    assert r["receipts"]==before_parts["receipts"]
    # Direct and preview must both honor the same part boundaries.
    for cap in (N+57,N+89,2*N+6,len(target)):
        pair(j,(*options,JOIN,"--jobs",3),full,cap)
    q=j.plan(*options,JOIN,"--report-only","--preview-budget",256)
    estimate=j.run(q)
    pr=estimate["summary"]["preview"]
    assert pr["fragments"]==pr["files"]==2 and pr["bytes"]==len(target)-N-1
    prefix=key+"@"
    seal=stats(j,q)["snapshot"]
    assert extract(sample(j,q,seal,[prefix+str(a)+":32" for a in (2*N-16,3*N-16)]))==[
        target[a-16:a+16] for a in (2*N,3*N)]
    for pos in (N-1,2*N+88):
        sample(j,q,stats(j,q)["snapshot"],[prefix+str(pos)+":3"],fail=True)
    assert j.src.read_bytes()==raw
    print("CP02f adjacent 4 to 2, 2 cross-boundary samples, 2 gaps denied, 4 limits, 3 index reads",flush=True)
    spec=dict(members=[dict(id="disk",path=str(j.src))],target="disk")
    for stage in ("validated","batch-reserved","batch-writing","batch-ready","intent","published","receipt"):
        t=Job(exe,worker,root/stage,spec,(*options,JOIN,"--jobs",2))
        g=t.plan()
        t.stop(g,stage)
        t.call("resume",g)
        r=t.report(g)
        assert t.files(g,r)==[b for off,b in want]
        assert r["receipts"]==merged["receipts"]
        stable=snapshot(t.output(g))
        t.call("resume",g)
        assert snapshot(t.output(g))==stable and r["receipts"]==t.report(g)["receipts"]
    print("CP02f exits 7, resumes 14, logical receipts stable",flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("Use the test lab")
    with TemporaryDirectory() as d:test(Path(sys.argv[1]).resolve(),os.environ["DRE_RESTART_TEST"],Path(d))

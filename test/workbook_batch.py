"""RU04d. Review all copies once and search only verified content groups."""
from collections import Counter
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from biff import mini, trial_records
from restart import snapshot
from selectfiles import Job
from workbook_receipt import CAP, TERM, example, invoke, job, mapping
from xlsx import SHEET, contents, packed, parts

TAG="RU04d"


def deliveries(exe,root,files,*extra):
    root.mkdir()
    raw=b"".join(part+bytes(701) for part in files)
    j=Job(exe,root,"zip",raw)
    plan=j.plan("--driver","cfb",*extra)
    path=root/"plan.json"
    path.write_text(json.dumps(plan))
    cli(exe,"run","--plan",path,"--approve",plan["id"])
    ref=("--work",j.work,"--job",plan["id"])
    data=cli(exe,"query",*ref)
    seal=cli(exe,"query",*ref,"--stats")["snapshot"]
    records=data["receipts"]
    assert Counter(digest(x) for x in files)==Counter(x["sha256"] for x in records),(len(files),len(records))
    by_hash={}
    for rec in records:
        by_hash.setdefault(rec["sha256"],[]).append(rec)
    ids=[]
    paths=[]
    for content in files:
        r=by_hash[digest(content)].pop(0)
        ids.append(r["candidate_id"])
        paths.append(j.out/("job-"+plan["id"])/r["file"])
        assert r["verified"] and paths[-1].read_bytes()==content
    assert len(set(ids))==len(ids)
    (root/"source").rename(root/"offline")
    return j,plan,seal,ids,paths


def command(j,p,seal,ids,limit,expanded,top=3):
    opts=[v for x in ids for v in ("--candidate",x)]
    return list(map(str,[j.exe,"workbook-batch","--plan",j.root/"plan.json","--approve",p["id"],
                    "--snapshot",seal,*opts,"--max-read",limit,
                    "--max-expanded",expanded,"--limit",top,"--text-stdin"]))


def check(exe,old,root):
    x,n=example()
    z=packed(contents(x),comment=b"restored variant")
    assert x!=z and contents(x)==contents(z)
    bad=contents(x)
    bad[SHEET]=bad[SHEET].replace(b'r="A1"',b'r="A0"')
    damaged=packed(bad)
    y=mini(trial_records().ljust(769,b"\0"))
    (other,_),_=parts()
    files=[x,y,other,x,z,damaged,y]
    total=sum(map(len,files))
    j,p,seal,ids,paths=deliveries(exe,root/"set",files)
    before=snapshot(j.work),snapshot(j.out)
    order=[3,2,4,0,5,1,6]

    def args(seq=order,cap=total,exp=n*3,top=1):
        return command(j,p,seal,[ids[i] for i in seq],cap,exp,top)
    base=args()
    result=invoke(base,TERM)
    groups=result.pop("groups")
    assert result==dict(job_id=p["id"],snapshot=seal,checked=7,distinct=5,searched=3,unsupported=2,
                         read_bytes=total,expanded_bytes=n*3,matches=2,returned=1,truncated=True),result
    for group,seq in zip(groups,[[3,0],[2],[4],[5],[1,6]],strict=True):
        content=files[seq[0]]
        assert group["candidate_ids"]==[ids[i] for i in seq]
        assert (group["sha256"],group["bytes"])==(digest(content),len(content))
        if content in (other,damaged):
            assert group["status"]=="unsupported" and "workbook" not in group
            continue
        assert group["status"]=="searched"
        r=group["workbook"]
        assert "sha256" not in r and "bytes" not in r and r["sheets"]==r["text_cells"]==1
        assert r["matches"]==int(content!=y) and r["truncated"]==(content==z)
        assert r.get("hits",[])==([dict(sheet=1,row=1,column=1)] if content==x else [])
    more=invoke(args(order[::-1],top=2)+["--contains"],TERM[-1])
    assert more["returned"]==more["matches"]==2 and not more["truncated"]
    assert [v["candidate_ids"] for v in more["groups"]]==[[ids[i] for i in a] for a in [[6,1],[5],[0,3],[4],[2]]]
    assert invoke(base,"A😀")["matches"]==1
    none=invoke(base,"else")
    assert none["matches"]==none["returned"]==0 and none["unsupported"]==2 and not none["truncated"]
    pair=invoke(args([3,0,1,6],cap=(len(x)+len(y))*2,exp=n),"A😀")
    assert pair["matches"]==1 and pair["distinct"]==2 and pair["expanded_bytes"]==n
    assert pair["groups"][-1]["workbook"]["format"]=="xls-biff8"
    assert before==(snapshot(j.work),snapshot(j.out))
    print(TAG,"offline",len(files),len(groups),result["searched"],result["unsupported"],result["matches"],result["returned"])
    denied=[args([]),args([1,1]),args(cap=total-1),args(exp=n*3-1),
            args([3,0],cap=len(x)),args([3,0,4],exp=n),base[:-1],
            base+["--candidate","absent"],base+["--candidate","../elsewhere"],
            base+["--include-data"],args(top=257),args(top=0),args(cap=CAP+1),args(exp=CAP+1)]
    for flag in ("--approve","--snapshot"):
        mod=base[:]
        mod[mod.index(flag)+1]="0"*64
        denied.append(mod)
    for cmd in denied:
        invoke(cmd,TERM,fail=True)
    for idx in [0,3,6,2,5]:
        path=paths[idx]
        raw=path.read_bytes()
        mode=path.stat().st_mode
        path.chmod(0o600)
        try:
            path.write_bytes(raw[:-1]+bytes([raw[-1]^1]))
            invoke(base,TERM,fail=True)
            # Changes outside the selection do not affect this review.
            assert invoke(args([4],exp=n),TERM)["matches"]==1
        finally:
            path.write_bytes(raw)
            path.chmod(mode)
    other_path=j.root/"saved"
    paths[0].rename(other_path)
    try:
        invoke(base,TERM,fail=True)
        paths[0].symlink_to(other_path)
        invoke(base,TERM,fail=True)
        paths[0].unlink()
    finally:
        other_path.rename(paths[0])
    os.link(paths[0],other_path)
    try:
        invoke(base,TERM,fail=True)
    finally:
        other_path.unlink()
    assert before==(snapshot(j.work),snapshot(j.out))
    assert invoke(base,TERM)["returned"]==1
    print(TAG,"rejected",len(denied),5,3)
    j2,p2,seal2,copies,_=deliveries(exe,root/"many",[x]*65)
    full=command(j2,p2,seal2,copies[:64],64*len(x),n)
    report=invoke(full,TERM)
    assert report["checked"]==64 and report["distinct"]==report["searched"]==1 and report["matches"]==1
    assert report["expanded_bytes"]==n and report["read_bytes"]==64*len(x)
    assert report["groups"][0]["candidate_ids"]==copies[:64]
    invoke(full+["--candidate",copies[64]],TERM,fail=True)
    print(TAG,"copies",report["checked"],report["distinct"],report["read_bytes"],report["expanded_bytes"])
    mapped=job(exe,root/"mapped","iso9660",mapping(x),"--include-live","--portable-names","--match-sha256",digest(x))
    assert invoke(command(*mapped[:3],[mapped[3]],len(x),n),TERM)["matches"]==1
    cap=job(exe,root/"cap","iso9660",mapping(x),"--include-live","--match-sha256",digest(x),"--max-expanded",n-1)
    invoke(command(*cap[:3],[cap[3]],CAP,CAP),TERM,fail=True)
    lim=job(exe,root/"lim","zip",x,"--allow-partial","--copy-to-limit","--max-write",len(x)-3,limited=True)
    invoke(command(*lim[:3],[lim[3]],CAP,CAP),TERM,fail=True)
    print(TAG,"mapped",1,2)
    if old:
        invoke([str(old),*base[1:]],TERM,fail=True)
        ab,pb,sb,ib,_=deliveries(old,root/"prior",[x,x,y])
        ab.exe=exe
        assert invoke(command(ab,pb,sb,ib,CAP,n),TERM)["checked"]==3
        print("workbook batch earlier receipts",3)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    with TemporaryDirectory() as td:
        check(Path(sys.argv[1]).resolve(strict=True),Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None,Path(td))

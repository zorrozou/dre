"""RU04c. Query exact verified deliveries with their sources offline."""
from io import BytesIO
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from biff import mini as small_xls, trial_records
from iso9660 import B, mini
from restart import snapshot
from selectfiles import Job
from workbook_xlsx import verify
from xlsx import SHEET, contents, packed, parts

TAG="RU04c"
CAP=64<<20
TERM="林间清单"


def example():
    (_,base),_=parts()
    doc=contents(base)
    line='<c r="A1" t="inlineStr"><is><t>'+TERM+'</t></is></c>'
    doc[SHEET]=doc[SHEET].replace(b'<c r="A1"><v>7301</v></c>',line.encode())
    assert TERM.encode() in doc[SHEET]
    n=B*2+101-len(packed(doc))
    assert n>0
    data=packed(doc,comment=b"+"*n)
    assert len(data)==B*2+101
    return data,sum(map(len,doc.values()))


def mapping(data):
    image,_=mini()
    raw=bytearray(image)
    for i,block in enumerate((38,25,45)):
        part=data[i*B:(i+1)*B]
        raw[block*B:block*B+len(part)]=part
    assert data not in raw
    return bytes(raw)


def job(exe,root,driver,data,*extra,limited=False):
    root.mkdir()
    j=Job(exe,root,driver,data)
    p=j.plan(*extra)
    spec=root/"plan.json"
    spec.write_text(json.dumps(p))
    cli(exe,"run","--plan",spec,"--approve",p["id"])
    ref=("--work",j.work,"--job",p["id"])
    report=cli(exe,"query",*ref)
    stats=cli(exe,"query",*ref,"--stats")
    rec,=report["receipts"]
    path=j.out/("job-"+p["id"])/rec["file"]
    assert rec["verified"] and digest(path.read_bytes())==rec["sha256"]
    assert bool(rec.get("limited_from"))==limited
    (root/"source").rename(root/"offline")
    return j,p,stats["snapshot"],rec["candidate_id"],path


def command(j,p,seal,who,limit,expanded,top=3):
    return list(map(str,[j.exe,"workbook-find","--plan",j.root/"plan.json","--approve",p["id"],
                    "--snapshot",seal,"--candidate",who,"--max-record",limit,
                    "--max-expanded",expanded,"--limit",top,"--text-stdin"]))


def invoke(args,word,fail=False):
    raw=word if isinstance(word,bytes) else (word+"\n").encode()
    run=subprocess.run(args,input=raw,capture_output=True,timeout=30)
    assert TERM.encode() not in run.stdout+run.stderr and "A😀".encode() not in run.stdout+run.stderr
    if fail:
        assert run.returncode==1 and run.stderr and not run.stdout,(args[1],run.returncode)
        return
    assert run.returncode==0 and not run.stderr,run.stderr[:127]
    obj=json.loads(run.stdout)
    assert len(run.stdout.splitlines())==1
    return obj


def success(j,p,seal,who,path,raw,expanded,word,fmt,ncells):
    assert path.read_bytes()==raw
    args=command(j,p,seal,who,len(raw),expanded)
    before=snapshot(j.work),snapshot(j.out)
    for term,options,total in [(word,[],1),(word[-1],["--contains"],1),(word+"other",[],0)]:
        result=invoke(args+options,term)
        r=result.pop("workbook")
        assert result==dict(job_id=p["id"],snapshot=seal,candidate_id=who)
        verify(r,raw,fmt,1,0,ncells,1,total,3,[(1,1,1)]*total)
    assert before==(snapshot(j.work),snapshot(j.out))
    return args


def negative(j,p,seal,who,path,limit,expanded):
    args=command(j,p,seal,who,limit,expanded)
    work=snapshot(j.work)
    out=snapshot(j.out)
    cases=[]
    for flag,v in [("--approve","0"*64),("--snapshot","b"*64),("--candidate","missing"),("--candidate","../elsewhere"),
                   ("--max-record",limit-1),("--max-record",CAP+1),("--max-expanded",expanded-1),("--max-expanded",0),
                   ("--limit",0),("--limit",257)]:
        after=args[:]
        after[args.index(flag)+1]=str(v)
        cases.append(after)
    cases.extend([args[:-1],args+["--include-data"],args+["--text", "other"]])
    for cmd in cases:
        invoke(cmd,TERM,fail=True)
    for word in [b"",b"\n",b"line\nline",b"ab\x00z",b"\xff",b"a"*1025]:
        invoke(args,word,fail=True)
    # Keep the reviewed ID, change only a plan field in the disposable copy.
    spec=j.root/"plan.json"
    backup=spec.read_bytes()
    doc=json.loads(backup)
    doc["request"]["output"]=str(j.root/"alternate")
    try:
        spec.write_text(json.dumps(doc))
        invoke(args,TERM,fail=True)
    finally:
        spec.write_bytes(backup)
    original=path.read_bytes()
    mode=path.stat().st_mode
    path.chmod(0o600)
    try:
        for content in (original[:-1],original[:-1]+b"!"):
            assert content!=original
            path.write_bytes(content)
            invoke(args,TERM,fail=True)
        path.write_bytes(original)
    finally:
        path.chmod(mode)
    other=j.root/"kept"
    path.rename(other)
    try:
        invoke(args,TERM,fail=True)
        path.symlink_to(other)
        invoke(args,TERM,fail=True)
        path.unlink()
    finally:
        other.rename(path)
    os.link(path,other)
    try:
        invoke(args,TERM,fail=True)
    finally:
        other.unlink()
    assert work==snapshot(j.work) and out==snapshot(j.out)
    assert invoke(args,TERM)["workbook"]["matches"]==1
    print(TAG,"rejected",len(cases),6,1,5)


def check(exe,old,root):
    x,n=example()
    y=small_xls(trial_records().ljust(769,b"\0"))
    z=job(exe,root/"zip","zip",x)
    args=success(*z,x,n,TERM,"zip-xlsx",1)
    if old:
        invoke([str(old),*args[1:]],TERM,fail=True)
    negative(*z,len(x),n)
    c=job(exe,root/"cfb","cfb",y)
    success(*c,y,1,"A😀","xls-biff8",2)
    full=job(exe,root/"file","iso9660",mapping(x),"--include-live","--portable-names","--match-sha256",digest(x))
    success(*full,x,n,TERM,"zip-xlsx",1)
    assert full[4].name!=full[3]+".bin"
    limited=job(exe,root/"limit","zip",x,"--allow-partial","--copy-to-limit","--max-write",len(x)-16,limited=True)
    invoke(command(*limited[:4],len(x),n),TERM,fail=True)
    # Valid ZIP without a workbook must not be reported as zero matches.
    (word,_),_=parts()
    other=job(exe,root/"doc","zip",word)
    invoke(command(*other[:4],CAP,CAP),TERM,fail=True)
    # A higher query cap cannot lift the original approved expansion limit.
    capped=job(exe,root/"capped","iso9660",mapping(x),"--include-live","--match-sha256",digest(x),"--max-expanded",n-1)
    invoke(command(*capped[:4],CAP,CAP),TERM,fail=True)
    if old:
        # New query can inspect a pre-existing, unmodified finished job.
        before=job(old,root/"before","zip",x)
        before[0].exe=exe
        success(*before,x,n,TERM,"zip-xlsx",1)
        print("workbook earlier receipt reopened",1)
    print(TAG,"offline",3,9,len(x),len(y),3)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    with TemporaryDirectory() as td:
        check(Path(sys.argv[1]).resolve(strict=True),Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None,Path(td))

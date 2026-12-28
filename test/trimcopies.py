"""Check independent zero-trimmed copies without changing the source or original."""
from collections import Counter
from copy import deepcopy
import json

from preview import Pair, GZIP, LUCENE, BODY, PREVIEW, record, cli, digest
from restart import Job, snapshot
from queryreports import audit
from pathlib import Path
import os,sys,subprocess,hashlib
from tempfile import TemporaryDirectory
def samples():
    return {
      "tree":bytes(8*4096)+b"".join(bytes([i%251])*4000+bytes(96)+bytes(4096) for i in range(1,14)),
      "tree2":b"".join(bytes([i])*4096+bytes(4096) for i in range(20,29))+bytes([39])*4096,
      "tree3":bytes(42)+b"".join(bytes([i])*4096+bytes(4096*2) for i in range(30,42))+b"trail"+bytes(97),
      "unchanged": b"no-pads"*80,
      "begin":bytes(559)+b"leading bytes",
      "tail":b"trailing bytes"+bytes(200),
      "padded":bytes(4777)+b"padded\0inside"+bytes(8427),
      "sparse":bytes(4096*3)+b"ABC"+bytes(4096*4)+b"XYZ"+bytes(22991),
      "tiny":b"\0x\0",
      "zeros":bytes(8501),
      "blank":b"",
    }
def deleted(path):
    with path.open("xb") as stream:stream.truncate(32<<20)
    subprocess.run(["mkfs.ext4","-F","-q","-b","4096",path],check=True,capture_output=True,timeout=45)
    cmds=["mkdir /lab"]
    for k,data in samples().items():
        (path.parent/k).write_bytes(data)
        cmds.append(f"write {k} /lab/{k}")
    for k in samples():cmds.append(f"rm /lab/{k}")
    subprocess.run(["debugfs","-w","-f","-",path],cwd=path.parent,check=True,capture_output=True,timeout=45,input=("\n".join(cmds)+"\n").encode())
    path.chmod(0o400)
    return path.read_bytes()

TRIM="--trim"
EXT=("--driver","ext4","--allow-partial")
AGGRESSIVE=(*EXT,"--method","aggressive")


def old_files(image,option,mode):
    tool=Path(os.environ["DRE_EXT_ORIGINAL"])
    assert digest(tool.read_bytes())=="07a0e42bcd742c9b1b7c40ba417973ca568bfa08b79c0bb19516de7e546e993d"
    runner=Path(os.environ["DRE_EXT_MODES"])/option
    with TemporaryDirectory(dir=os.environ["DRE_TEST_DATA"]) as tmp:
        root=Path(tmp)
        src=root/"source"
        src.write_bytes(image)
        src.chmod(0o400)
        out=root/"out"
        out.mkdir()
        subprocess.run(["bash",runner,tool,"--"+mode,out,src],check=True,capture_output=True,cwd=out,timeout=90)
        assert src.read_bytes()==image
        return {f.name:f.read_bytes() for f in out.rglob("*") if f.is_file()
                and f.suffix not in {".log",".json",".jsonl",".csv"}}


def check_files(where,r):
    ordinary=r["receipts"] or []
    copies=r.get("trimmed",[])
    packed=r.get("raw_fragments",{}).get("receipts") or []
    assert sorted(snapshot(where))==sorted(t["file"] for t in ordinary+packed+copies)
    actual={}
    for t in ordinary+packed+copies:
        f=where/t["file"]
        b=f.read_bytes()
        assert f.stat().st_nlink==1 and t["verified"] and digest(b)==t["sha256"] and len(b)==t["logical"]["length"]
        actual[t["file"]]=b
    inputs,outputs=[],[]
    for t in ordinary:
        b=actual[t["file"]]
        inputs.append(b)
        if not b.strip(b"\0") or t.get("inferred_zero_bytes"):continue
        new=b.strip(b"\0")
        item=copies[len(outputs)]
        assert item["file"]==t["file"]+".trimmed"
        assert item["candidate_id"]==t["candidate_id"]
        assert actual[item["file"]]==new
        assert item["logical"]["offset"]==t["logical"]["offset"]+len(b)-len(b.lstrip(b"\0"))
        outputs.append(new)
    s=r["summary"]
    assert len(ordinary)==s["delivered"]
    assert len(copies)==len(outputs)==s.get("trim_files",0)
    assert sum(map(len,outputs))==s.get("trim_written",0)
    assert sum(map(len,actual.values()))==s["written"]
    return inputs,outputs


def checked(j,*args):
    image=j.src.read_bytes()
    preview=j.plan(*args,TRIM,PREVIEW)
    proposed=j.run(preview)
    assert not proposed.get("receipts") and not proposed.get("trimmed")
    f=proposed["summary"]["preview"]
    assert j.run(preview,"resume")["summary"]["preview"]==f
    p=j.plan(*args,TRIM)
    assert "+trim-copy/1" in p["algorithm"]
    r=j.run(p)
    assert r["candidates"]==proposed["candidates"]
    folder=j.target/("job-"+p["id"])
    inputs,outputs=check_files(folder,r)
    assert f["files"]==len(inputs) and f["bytes"]==r["summary"]["written"]
    assert f.get("trim_files",0)==len(outputs)
    assert f.get("trim_written",0)==sum(map(len,outputs))
    s,_=audit(j.exe,j.ref(p),page=3)
    assert s["written"]==f["bytes"] and s["receipts"]==len(inputs)
    assert s.get("trim_files",0)==f.get("trim_files",0)
    assert s.get("trim_written",0)==f.get("trim_written",0)
    tree=cli(j.exe,"query",*j.ref(p),"--tree","--unplaced")
    assert tree["job_id"]==p["id"]
    before=snapshot(folder)
    again=j.run(p,"resume")
    assert again.get("trimmed")==r.get("trimmed") and before==snapshot(folder)
    assert j.src.read_bytes()==image
    return inputs,outputs,p,r


def ext(exe,old):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        image=deleted(root/"mk")
        wanted=[b for b in samples().values() if b.strip(b"\0")]
        assert len(wanted)==9
        j=Pair(exe,root,image)
        for opts in (AGGRESSIVE,(*EXT,"--method","normal"),EXT):
            inputs,outputs,p,r=checked(j,*opts)
            assert Counter(inputs)==Counter(wanted)
            assert Counter(outputs)==Counter(b.strip(b"\0") for b in wanted)
            assert sum(map(len,outputs))==344580
            uncut=j.plan(*opts,"--no-trim")
            assert uncut==j.plan(*opts)
            regular=j.run(uncut)
            assert regular["receipts"]==r["receipts"] and not regular.get("trimmed")
            assert regular["summary"]["written"]==sum(map(len,wanted))
            assert regular["candidates"]==r["candidates"]
        print("CP01b ext4 3 modes, 9 exact originals",sum(map(len,wanted)),"bytes and 9 copies",sum(map(len,outputs)),"bytes",flush=True)
        for flags in [("--list-only",),(),(TRIM,),(TRIM,PREVIEW)]:
            prev=j.plan(*AGGRESSIVE,"--save-index",*flags)
            indexed=j.run(prev)
            candidate=next(x for x in indexed["candidates"] if x["region"]["length"]==len(samples()["tree3"]))
            more=(*AGGRESSIVE,"--from-index",indexed["summary"]["index_id"],"--candidate",candidate["id"])
            a=j.plan(*more)
            only=j.run(a)
            assert len(only["receipts"])==1 and not only.get("trimmed")
            inp,clipped,_,_=checked(j,*more)
            assert inp==[samples()["tree3"]] and clipped==[inp[0].strip(b"\0")]
        print("CP01b 4 source index plans with independent copy grant and preview",flush=True)
        if old:
            for mode in ("normal","aggressive"):
                base=old_files(image,"default",mode)
                assert base==old_files(image,"no-trim",mode)
                result=old_files(image,"trim",mode)
                extra={k:v for k,v in result.items() if k.endswith(".trimmed")}
                assert {k:v for k,v in result.items() if k not in extra}==base
                if mode=="normal":
                    assert not extra and Counter(base.values())==Counter(wanted)
                else:
                    assert len(base)==len(extra)==3
                    assert all(extra[k+".trimmed"]==b.strip(b"\0") for k,b in base.items())
                    assert Counter(extra.values())==Counter(samples()[key].strip(b"\0") for key in ("tree","tree2","tree3"))
                    assert not Counter(extra.values())-Counter(outputs)
                print("CP01b reference",mode,len(base),"originals",sorted(map(len,base.values())),len(extra),"copies",sorted(map(len,extra.values())),flush=True)
def cases(exe):
    raw=("--carve-raw-fragments","--blocksize",512)
    for data,opts,count in [
        (BODY, GZIP,1),
        (b"first"+BODY+bytes(70)+BODY,GZIP,2),
        (BODY+b"q"*2048,(*raw,*GZIP,"--allow-partial","--gap","800:5"),1),
        (record(),(*LUCENE,"--gap","2048:1024","--allow-partial"),2),
        (record(),(*LUCENE,"--gap","2048:1024"),0),
        (bytes(512),GZIP,0),
    ]:
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),data)
            inputs,derived,p,r=checked(j,*opts)
            assert len(inputs)==len(derived)==count
            if count==2 and opts[1]=="lucene":
                assert inputs==[data[:2048],data[3072:]]
                assert r["trimmed"][1]["logical"]["offset"]>=3072
            if "--carve-raw-fragments" in opts:
                assert r["summary"]["raw_files"]>=3
    print("CP01b 6 mixed and split delivery controls, preview, query, resume",flush=True)


def controls(exe):
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),BODY)
        for flags in ((*GZIP,"--no-trim"),("--driver","ext4","--list-only"),("--carve-raw-fragments",),("--layout",)):
            j.plan(*flags,TRIM,fail=True)
        needed=len(BODY)+len(BODY.strip(b"\0"))
        short=j.plan(*GZIP,TRIM,"--max-write",needed-1)
        changed=deepcopy(short)
        changed["request"]["trim"]=False
        j.run(changed,fail=True)
        assert not list(j.work.iterdir())
        j.run(short,fail=True)
        j.run(short,"resume",fail=True)
        assert not list(j.target.iterdir())
        p=j.plan(*GZIP,TRIM,"--max-write",needed)
        r=j.run(p)
        assert r["summary"]["written"]==needed
        assert check_files(j.target/("job-"+p["id"]),r)==([BODY],[BODY.strip(b"\0")])
    print("CP01b 4 invalid combinations, altered plan, one-byte-short write grant withheld, exact grant delivered",flush=True)

def records(exe):
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),BODY*3)
        p=j.plan(*GZIP,TRIM)
        r=j.run(p)
        dest=j.target/("job-"+p["id"])
        path=j.work/("job-"+p["id"])/"state.json"
        original=path.read_bytes()
        files=snapshot(dest)
        for case in range(12):
            body=json.loads(original)["body"]
            rr=body["report"]
            copies=rr["trimmed"]
            item=copies[0]
            if case==0:item["candidate_id"]="0"*64
            if case==1:item["file"]=rr["receipts"][0]["file"]
            if case==2:item["logical"]["offset"]+=11
            if case==3:item["verified"]=False
            if case==4:item["sha256"]="0"*64
            if case==5:copies.reverse()
            if case==6:rr["summary"]["trim_files"]+=1
            if case==7:rr["summary"]["trim_written"]-=1
            if case==8:body["trim_count"]+=1
            if case==9:body["trim_seal"]="f"*64
            if case==10:
                old=copies.pop()
                rr["summary"]["trim_files"]-=1
                for key in ("trim_written","written"):
                    rr["summary"][key]-=old["logical"]["length"]
            if case==11:body["plan"]["request"]["trim"]=False
            raw=json.dumps(body,separators=(",",":")).encode()
            path.write_bytes(b'{"digest":"'+digest(raw).encode()+b'","body":'+raw+b'}')
            cli(exe,"query",*j.ref(p),fail=True)
            j.run(p,"resume",fail=True)
            assert snapshot(dest)==files
        path.write_bytes(original)
        assert j.run(p,"resume")["trimmed"]==r["trimmed"]
        copy=dest/r["trimmed"][0]["file"]
        base=dest/r["receipts"][0]["file"]
        data=copy.read_bytes()
        copy.write_bytes(bytes(len(data)))
        j.run(p,"resume",fail=True)
        assert copy.read_bytes()==bytes(len(data)) and base.read_bytes()==BODY
        copy.unlink()
        copy.symlink_to(base)
        j.run(p,"resume",fail=True)
        assert copy.is_symlink() and base.read_bytes()==BODY
        copy.unlink()
        copy.write_bytes(data)
        j.run(p,"resume")
    print("CP01b 12 inconsistent records denied on query and resume; damaged or linked copies not replaced",flush=True)


def restart(exe,worker):
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        src=root/"src"
        src.write_bytes(BODY)
        src.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(src))],target="m")
        flags=(*GZIP,TRIM)
        for stage in ("reserved","writing","intent","published","receipt"):
            j=Job(exe,worker,root/stage,spec,flags)
            p=j.plan()
            r=j.stop(p,stage,second=True)
            assert len(r["receipts"])==1 and len(r.get("trimmed",[]))==int(stage=="receipt")
            before=cli(exe,"query","--work",j.work,"--job",p["id"],"--stats")
            assert before["receipts"]==1
            original=j.output(p)/r["receipts"][0]["file"]
            inode=original.stat().st_ino
            j.call("resume",p)
            after=j.report(p)
            assert check_files(j.output(p),after)==([BODY],[BODY.strip(b"\0")])
            stable=snapshot(j.output(p))
            j.call("resume",p)
            assert stable==snapshot(j.output(p))
            assert original.stat().st_ino==inode and original.read_bytes()==BODY
        j=Job(exe,worker,root/"conflict",spec,flags)
        p=j.plan()
        r=j.stop(p,"intent",second=True)
        original=j.output(p)/r["receipts"][0]["file"]
        new=j.output(p)/(original.name+".trimmed")
        new.write_bytes(b"keep")
        j.call("resume",p,fail=True)
        assert new.read_bytes()==b"keep" and original.read_bytes()==BODY
        new.unlink()
        j.call("resume",p)
        check_files(j.output(p),j.report(p))
    print("CP01b 5 real exits during copy publication plus a name collision, originals unchanged",flush=True)

def verify_driver(job,driver,checks,report):
    preview=job.plan(*checks,TRIM,PREVIEW)
    job.call("run",preview)
    s=job.report(preview)["summary"]["preview"]
    assert not job.output(preview).exists()
    p=job.plan(*checks,TRIM)
    job.call("run",p)
    r=job.report(p)
    assert report["receipts"]==r["receipts"] and report["candidates"]==r["candidates"]
    inputs,outputs=check_files(job.output(p),r)
    assert s["bytes"]==r["summary"]["written"] and s["files"]==len(inputs)
    assert s.get("trim_files",0)==len(outputs) and s.get("trim_written",0)==sum(map(len,outputs))
    seen=snapshot(job.output(p))
    job.call("resume",p)
    assert seen==snapshot(job.output(p))
    assert r.get("trimmed")==job.report(p).get("trimmed")
    print("CP01b FS05",driver,len(inputs),sum(map(len,inputs)),len(outputs),sum(map(len,outputs)),flush=True)

if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("unprivileged remote test host with assertions only")
    exe=Path(sys.argv[1]).resolve()
    ext(exe,"--reference" in sys.argv[2:])
    cases(exe)
    controls(exe)
    records(exe)
    if os.environ.get("DRE_RESTART_TEST"):
        restart(exe,os.environ["DRE_RESTART_TEST"])

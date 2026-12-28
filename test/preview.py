"""Compare two independent grants on the same synthetic source, in the lab."""
import copy
import json
import os
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory
import zlib

from queryreports import GZIP, LUCENE, BODY, audit, cli, digest, output, record

PREVIEW="--report-only"


class Pair:
    def __init__(self,exe,root,data):
        self.exe=exe
        self.root=root
        self.work,self.target,self.src=(root/k for k in ("work","out","src"))
        self.work.mkdir()
        self.src.write_bytes(data)
        self.src.chmod(0o400)

    def plan(self,*opts,fail=False):
        target=[] if PREVIEW in opts or "--list-only" in opts else ["--output",self.target]
        if target:
            self.target.mkdir(exist_ok=True)
        return cli(self.exe,"plan","--source",self.src,"--work",self.work,*target,*opts,fail=fail)

    def ref(self,p):
        return ("--work",self.work,"--job",p["id"])

    def run(self,p,op="run",grant=None,fail=False):
        f=self.root/(op+".json")
        f.write_text(json.dumps(p))
        s=cli(self.exe,op,"--plan",f,"--approve",grant or p["id"],fail=fail)
        if fail:
            return
        report=cli(self.exe,"query",*self.ref(p))
        assert s==report["summary"]
        return report

    def check(self,*flags):
        data=self.src.read_bytes()
        p=self.plan(PREVIEW,*flags)
        assert p["algorithm"].endswith("+report-only/1") and not p["output_object"]
        assert p["request"]["report_only"] and not p["request"]["output"]
        changed=copy.deepcopy(p)
        changed["request"]["report_only"]=False
        self.run(changed,fail=True)
        self.run(p,grant="0"*64,fail=True)
        assert not list(self.work.iterdir()) and not self.target.exists()
        r=self.run(p)
        prev=r["summary"]["preview"]
        assert r["summary"]["report_only"] and not r.get("receipts")
        assert not r.get("raw_fragments",{}).get("receipts") and not self.target.exists()
        a,rows=audit(self.exe,self.ref(p),page=256)
        assert not a["written"] and not a["receipts"] and not a["delivered_candidates"]
        assert a["report_only"] and a["preview"]==prev and not a.get("publication_in_progress")
        assert all(not x["written"] and not x["receipts"] for x in rows)
        tree=cli(self.exe,"query",*self.ref(p),"--tree","--unplaced")
        assert tree["report_only"]
        replay=self.run(p,"resume")
        assert replay["summary"]["preview"]==prev and replay["candidates"]==r["candidates"]
        assert not self.target.exists()
        actual=self.plan(*flags)
        assert actual["id"]!=p["id"] and not actual["request"].get("report_only")
        self.run(actual,grant=p["id"],fail=True)
        self.run(p,grant=actual["id"],fail=True)
        assert not list(self.target.iterdir())
        real=self.run(actual)
        assert real["candidates"]==r["candidates"]
        assert "preview" not in real["summary"] and "report_only" not in real["summary"]
        dest=self.target/("job-"+actual["id"])
        receipts=real["receipts"] or []
        raw=real.get("raw_fragments",{}).get("receipts") or []
        for item in receipts+raw:
            assert item["verified"] and digest((dest/item["file"]).read_bytes())==item["sha256"]
        n=len({i["candidate_id"] for i in receipts})
        assert prev["candidates"]==n and prev["files"]==len(receipts)
        assert prev["fragments"]==sum(i["file"].endswith(".part") for i in receipts)
        assert prev.get("raw_files",0)==len(raw)
        assert prev.get("raw_bytes",0)==sum(i["logical"]["length"] for i in raw)
        assert prev["bytes"]==sum(i["logical"]["length"] for i in receipts+raw)==real["summary"]["written"]
        assert not (self.target/("job-"+p["id"])).exists()
        for first,second in ((p,actual),(actual,p)):
            output(self.exe,"query",*self.ref(first),"--compare",second["id"],fail=True)
        assert self.src.read_bytes()==data
        return prev, r


def basic(exe):
    nested=bytearray(record())
    nested[123:123+len(BODY)]=BODY
    struct.pack_into(">Q",nested,len(nested)-8,zlib.crc32(nested[:-8]))
    raw=("--carve-raw-fragments","--blocksize",512)
    cases=[
        (BODY*3,GZIP,(3,3,0)),
        (bytes(50),GZIP,(0,0,0)),
        (record(),(*LUCENE,"--gap","2048:1024"),(0,0,0)),
        (record(),(*LUCENE,"--gap","2048:1024","--allow-partial"),(1,2,2)),
        (nested,("--outer-only",),(1,1,0)),
        (nested,(),(2,2,0)),
        (BODY,(*GZIP,"--directory","labs"),(0,0,0)),
        (BODY,(*GZIP,"--match-sha256",digest(BODY)),(1,1,0)),
        (BODY,(*GZIP,"--match-sha256",digest(b"other")),(0,0,0)),
        (bytes(512),raw,(0,0,0)),
        (BODY+b"q"*2048,(*raw,*GZIP,"--allow-partial","--gap","800:5"),(1,1,0)),
    ]
    for data,flags,counts in cases:
        with TemporaryDirectory() as tmp:
            pair=Pair(exe,Path(tmp),data)
            prev,_=pair.check(*flags)
            assert (prev["candidates"],prev["files"],prev["fragments"])==counts
    with TemporaryDirectory() as tmp:
        pair=Pair(exe,Path(tmp),BODY*3)
        for flags in (["--output",pair.work],["--list-only"],["--max-write",1],["--layout"],
                      ["--find-volumes"],["--probe-backups"],["--probe-block-sizes","4096"],
                      ["--inspect-directories"],["--inspect-allocation","0:10"]):
            pair.plan(PREVIEW,*flags,fail=True)
        assert not list(pair.work.iterdir())
    print("FC09b",len(cases),"paired reports and deliveries, no output paths, 9 incompatible requests",flush=True)

def filesystem(exe):
    import squashfs
    image=squashfs.make({"docs/body":BODY,"docs/empty":b"","docs/other":BODY*2})
    opts=("--driver","squashfs","--include-live")
    with TemporaryDirectory() as tmp:
        j=Pair(exe,Path(tmp),image)
        prev,r=j.check(*opts,"--check-stream","gzip")
        assert prev["files"]==prev["candidates"]==3 and prev["bytes"]==len(BODY)*3
        assert r["summary"]["stream_records"]==3
    for source in ((PREVIEW,),("--list-only",),("--max-write",len(BODY)*3)):
        with TemporaryDirectory() as tmp:
            j=Pair(exe,Path(tmp),image)
            p=j.plan(*opts,"--save-index",*source)
            r=j.run(p)
            index=r["summary"]["index_id"]
            item=next(x for x in r["candidates"] if x["region"]["length"]==len(BODY))
            flags=(*opts,"--from-index",index,"--candidate",item["id"])
            preview=j.plan(*flags,PREVIEW)
            q=j.run(preview)
            assert q["summary"]["preview"]["bytes"]==len(BODY) and not q["receipts"]
            assert q["summary"]["reused_index"]==index
            actual=j.plan(*flags)
            h=j.run(actual)
            assert h["candidates"]==q["candidates"] and h["summary"]["written"]==len(BODY)
            other=j.plan(*flags,PREVIEW,"--match-sha256",digest(b"another"))
            denied=j.run(other)
            assert denied["summary"]["preview"]["bytes"]==0 and denied["summary"]["withheld"]==1
    print("FC09b live links, empty file, 3 stream observations, 3 index origins to preview and actual",flush=True)


def interruptions(exe,worker):
    from restart import Job
    image=bytes((4<<20)-2)+BODY*70
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        src=root/"disk"
        src.write_bytes(image)
        src.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(src))],target="m")
        for phase in ("batch","validation-batch","validated"):
            j=Job(exe,worker,root/phase,spec,GZIP)
            p=j.plan(PREVIEW)
            j.stop(p,phase,second=phase=="validation-batch")
            ref=("--work",j.work,"--job",p["id"])
            a,_=audit(exe,ref,page=256)
            assert a["report_only"] and not a.get("preview") and not a["finished"]
            if phase=="validated":
                assert a["status"]=="reviewing"
            j.call("resume",p)
            a,_=audit(exe,ref,page=256)
            assert a["finished"] and not a["written"] and not a["receipts"]
            assert a["preview"]["files"]==70 and a["preview"]["bytes"]==70*len(BODY)
            assert not list(j.out.iterdir())
        j=Job(exe,worker,root/"budget",spec,GZIP)
        p=j.plan(PREVIEW,"--max-candidates","2")
        j.call("run",p,fail=True)
        a,_=audit(exe,("--work",j.work,"--job",p["id"]))
        assert a["status"]=="budget_exhausted" and a["report_only"] and "preview" not in a
        assert not list(j.out.iterdir())
    print("FC09b 3 process exits and one exhausted budget, no early estimates or publication",flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("use the unprivileged remote lab with assertions")
    binary=Path(sys.argv[1]).resolve()
    basic(binary)
    if os.getenv("DRE_RESTART_TEST"):
        filesystem(binary)
        interruptions(binary,os.environ["DRE_RESTART_TEST"])

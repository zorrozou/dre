"""Independent metadata, object and version selection tests."""
import json
import os
from pathlib import Path
import sys
import tempfile

from acceptance import cli
from btrfsset import pair, original, index
from ext4 import kernel_image, tool


class Job:
    def __init__(self, exe, root, driver, data):
        self.exe, self.root = exe,root
        self.out, self.work = root/"out", root/"work"
        self.out.mkdir()
        self.work.mkdir()
        if isinstance(data,bytes):
            path = self.source("source",data)
            src=["--source",path]
        else:
            members=[dict(id="east",path=self.source("east",data[0])),
                     dict(id="west",path=self.source("west",data[1]),role="btrfs")]
            doc=dict(members=members,views=[],target="east",
                     attachments=[dict(id="second", role="btrfs", view="west")])
            spec=root/"input.json"
            spec.write_text(json.dumps(doc))
            src=["--storage",spec]
        self.args=src+["--driver",driver,"--work",self.work]
    def source(self,name,b):
        path=self.root/name
        path.write_bytes(b)
        path.chmod(0o400)
        return str(path)
    def plan(self,*args,fail=False):
        if "--list-only" not in args:
            args=(*args,"--output",self.out)
        return cli(self.exe,"plan",*self.args,*args,fail=fail)
    def run(self,*args):
        p=self.plan(*args)
        plan=self.root/"plan"
        plan.write_text(json.dumps(p))
        auth=("--plan",plan,"--approve",p["id"])
        ref=("--work",self.work,"--job",p["id"])
        cli(self.exe,"run","--plan",plan,"--approve","0"*64,fail=True)
        s=cli(self.exe,"run",*auth)
        r=cli(self.exe,"query",*ref)
        assert s==r["summary"]
        tree=cli(self.exe,"query",*ref,"--tree")
        listing="--list-only" in args
        assert bool(tree.get("list_only"))==bool(s.get("list_only"))==listing
        sub=self.out/("job-"+p["id"])
        data=[(sub/rec["file"]).read_bytes() for rec in r.get("receipts") or []]
        if listing:
            assert not p["request"].get("output") and not sub.exists()
            assert not data and s["delivered"]==s["written"]==0
            assert all(c["grade"]==c["disposition"]=="listed" and c["readable"]==0 and not c["content"]
                       for c in r["candidates"] or [])
            changed=dict(p,request=dict(p["request"],list_only=False,output=str(self.out)))
            plan.write_text(json.dumps(changed))
            cli(self.exe,"resume",*auth,fail=True)
            plan.write_text(json.dumps(p))
        cli(self.exe,"resume",*auth)
        after=cli(self.exe,"query",*ref)
        assert r["summary"].get("index_id")==after["summary"].get("index_id")
        assert r["candidates"]==after["candidates"] and r["receipts"]==after["receipts"]
        return r,data


def ntfs(exe,root):
    path=root/"volume"
    with path.open("xb") as image:
        image.truncate(48<<20)
    tool("mkntfs","-F","-Q","-s",512,"-c",4096,path)
    src=root/"original"
    main=b"body"*52017
    stream=b"notes"*13
    src.write_bytes(main)
    tool("ntfscp",path,src,"/item")
    src.write_bytes(stream)
    tool("ntfscp","-N","notes",path,src,"/item")
    j=Job(exe,root,"ntfs",path.read_bytes())
    opts=["--include-live"]
    p,_=j.run(*opts,"--list-only")
    assert len(p["candidates"])==2
    a,b=sorted(p["candidates"],key=lambda c:c["file"]["key"].get("stream",""))
    key=a["file"]["key"]["object"]
    assert key==b["file"]["key"]["object"] and b["file"]["key"]["stream"]=="notes"
    assert a["id"]!=b["id"] and p["summary"]["read_bytes"]<path.stat().st_size
    by_id,bodies=j.run(*opts,"--object",key)
    assert sorted(bodies)==sorted([main,stream])
    one,bodies=j.run(*opts,"--candidate",b["id"])
    assert bodies==[stream] and len(one["candidates"])==1
    assert one["filesystems"][0]["filtered"]==1
    assert one["summary"]["read_bytes"]>=path.stat().st_size
    many=["--candidate",a["id"],"--candidate",b["id"]]
    assert j.plan(*opts,*many)==j.plan(*opts,*many[2:],*many[:2])
    no,data=j.run("--candidate",b["id"])
    assert not data and no["summary"]["unmatched"]==[b["id"]]
    for bad in [["--object",""],["--object",key,"--object",key],["--candidate","ntfs-zz"],
                ["--candidate",a["id"],"--object",key],["--object",key,"--driver","xfs"],
                ["--list-only","--driver","lucene"],["--list-only","--layout"],
                ["--list-only","--inspect-allocation","0:512"]]:
        j.plan(*bad,fail=True)
    print("select NTFS",path.stat().st_size,"listing",p["summary"]["read_bytes"],"one stream",one["summary"]["read_bytes"],"both",by_id["summary"]["read_bytes"],flush=True)


def xfs(exe,root):
    data=kernel_image("xfs")
    j=Job(exe,root,"xfs",data)
    p,_=j.run("--list-only")
    assert p["summary"]["read_bytes"]<len(data)
    assert len(p["candidates"])==4
    small,=[a for a in p["candidates"] if a["region"]["length"]==3]
    chosen=["--candidate",small["id"]]
    r,b=j.run(*chosen)
    assert b==[b"abc"] and r["candidates"][0]["grade"]=="mapped"
    r,b=j.run(*chosen,"--directory","project")
    assert not b and r["summary"]["withheld"]==1
    r,b=j.run("--list-only","--directory","project")
    assert not b and not r["candidates"]
    r,b=j.run("--object","not-an-inode","--object",small["file"]["key"]["object"])
    assert b==[b"abc"] and r["summary"]["unmatched"]==["not-an-inode"] and r["summary"]["status"]=="partial"
    print("select XFS",len(data),"listing",p["summary"]["read_bytes"],"3 byte object and three stale names withheld",flush=True)


def btrfs(exe,root):
    disks=pair(root,"raid1")
    j=Job(exe,root,"btrfs",disks)
    opts=["--include-live"]
    p,_=j.run(*opts,"--list-only")
    refs=index(p)
    before=refs["before/report"]
    after=refs["home/report"]
    k=before["file"]["key"]["object"]
    assert k==after["file"]["key"]["object"] and before["id"]!=after["id"]
    assert p["attachments"][0]["metadata_only"] and p["summary"]["read_bytes"]<sum(map(len,disks))
    truth=original()
    r,b=j.run(*opts,"--candidate",before["id"])
    assert b==[truth["before/report"]] and not r["attachments"][0].get("metadata_only")
    r,b=j.run(*opts,"--object",k)
    assert k==refs["raw"]["file"]["key"]["object"]
    assert not b and len(r["candidates"])==3 and r["summary"]["ambiguous_objects"]==[k]
    assert r["summary"]["withheld"]==3 and r["summary"]["status"]=="partial"
    assert len({c["file"]["key"]["tree"] for c in r["candidates"]})==3
    preview,b=j.run(*opts,"--list-only","--object",k)
    assert preview["summary"]["ambiguous_objects"]==[k] and len(preview["candidates"])==3
    r,b=j.run(*opts,"--candidate",after["id"],"--candidate",before["id"])
    assert sorted(b)==sorted([truth["before/report"],truth["home/report"]])
    r,b=j.run(*opts,"--object",k,"--directory","home")
    assert b==[truth["home/report"]]
    r,b=j.run(*opts,"--list-only","--directory","before")
    assert "home/report" not in index(r) and "before/report" in index(r)
    from acceptance import digest
    old_digest = digest(truth["before/report"])
    r,b=j.run(*opts,"--match-sha256",old_digest)
    assert b==[truth["before/report"]] and r["summary"]["digest_matches"]==1
    assert r["receipts"][0]["candidate_id"]==before["id"]
    assert index(r)["home/report"]["checked_sha256"]==digest(truth["home/report"])
    r,b=j.run(*opts,"--object",k,"--match-sha256",old_digest)
    assert not b and r["summary"]["ambiguous_objects"]==[k]
    assert not r["summary"].get("digest_checks") and r["summary"]["unmatched_sha256"]==[old_digest]
    print("ET04 digest Btrfs previous report, revised live file and ambiguous object withheld",flush=True)
    print("select Btrfs",sum(map(len,disks)),"listing",p["summary"]["read_bytes"],"three trees withheld, two requested versions verified",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1":
        raise SystemExit("isolated lab only")
    for fn in (ntfs,xfs,btrfs):
        with tempfile.TemporaryDirectory() as tmp:
            fn(Path(sys.argv[1]).resolve(),Path(tmp))

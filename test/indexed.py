"""Recovery with and without the optional metadata index, same images and grants."""
import json
import os
from pathlib import Path
import sys
import tempfile

from acceptance import cli
from btrfsset import pair, original, index
from ext4 import kernel_image, tool
from selectfiles import Job
from partitions import make_table


def deny(j,*args):
    p=j.plan(*args)
    path=j.root/"negative.json"
    path.write_text(json.dumps(p))
    cli(j.exe,"run","--plan",path,"--approve",p["id"],fail=True)
    assert not (j.out/("job-"+p["id"])).exists()


def compare(j,profile,opts,pick,expected):
    preview,none=j.run(*opts,"--list-only")
    assert not none and not preview["summary"].get("index_id")
    inventory,none=j.run(*opts,"--list-only","--save-index")
    key=inventory["summary"]["index_id"]
    assert inventory["candidates"]==preview["candidates"] and not none
    assert len(key)==129 and key.startswith(inventory["summary"]["job_id"]+".")
    flags=pick(inventory)
    raw,b=j.run(*opts,*flags)
    reused,c=j.run(*opts,*flags,"--from-index",key)
    assert b==c and sorted(c)==sorted(expected)
    assert reused["summary"]["reused_index"]==key
    for label in ("receipts","filesystems","candidates","layout","attachments","coverage"):
        assert raw.get(label)==reused.get(label),label
    fast,build,direct,bound=[r["summary"]["read_bytes"] for r in (preview,inventory,raw,reused)]
    saved=direct-bound
    assert saved>0 and build>fast and direct>bound
    print("index",profile,"list",fast,"build",build,"direct",direct,"reuse",bound,
          "saving",saved,"lower at",build//saved+1,"if listing", (build-fast)//saved+1,flush=True)
    # A normal unfiltered run can also retain the work it has already done.
    standard,all_bodies=j.run(*opts)
    saved_run,same_bodies=j.run(*opts,"--save-index")
    assert standard["summary"]["read_bytes"]==saved_run["summary"]["read_bytes"]
    assert standard["receipts"]==saved_run["receipts"] and all_bodies==same_bodies
    assert standard["candidates"]==saved_run["candidates"]
    stored=saved_run["summary"]["index_id"]
    assert stored!=key and not saved_run["summary"].get("list_only")
    second,b2=j.run(*opts,*flags,"--from-index",stored)
    assert b==b2 and second["summary"]["read_bytes"]==bound
    for label in ("receipts","filesystems","candidates","layout","attachments","coverage"):
        assert raw.get(label)==second.get(label),label
    print("index",profile,"regular and saved",standard["summary"]["read_bytes"],"increment",0,flush=True)
    return key,inventory,flags


def xfs(exe,root):
    j=Job(exe,root,"xfs",kernel_image("xfs"))
    key,inventory,flags=compare(j,"XFS",[],lambda doc:[
        "--candidate",next(a["id"] for a in doc["candidates"] if a["region"]["length"]==3)
    ],[b"abc"])
    deny(j,"--include-live","--from-index",key)
    deny(j,"--gap","8192:32","--from-index",key)
    deny(j,"--max-candidates",1,"--from-index",key)
    deny(j,"--from-index",key[:-1]+("0" if key[-1]!="0" else "1"))
    for bad in [["--candidate",flags[1]],["--directory","project"]]:
        j.plan("--save-index",*bad,fail=True)
    for bad in ["",key[:64],"x"*64+"."+key[65:],key+".bad"]:
        j.plan("--from-index",bad,fail=True)
    j.plan("--from-index",key,"--list-only",fail=True)
    j.plan("--from-index",key,"--save-index",fail=True)
    j.plan("--from-index",key,"--from-index",key,fail=True)
    r,b=j.run("--from-index",key,"--directory","project")
    assert not b and r["summary"]["withheld"]==4
    r,b=j.run("--from-index",key,"--allow-partial")
    assert len(b)==5 and r["summary"]["delivered"]==5
    print("index XFS known pieces, withheld old links and binding failures passed",flush=True)


def ntfs(exe,root):
    path=root/"volume"
    with path.open("xb") as image:
        image.truncate(48<<20)
    tool("mkntfs","-F","-Q","-s",512,"-c",4096,path)
    src=root/"original"
    src.write_bytes(b"body"*52017)
    tool("ntfscp",path,src,"/item")
    src.write_bytes(b"notes"*13)
    tool("ntfscp","-N","notes",path,src,"/item")
    j=Job(exe,root,"ntfs",path.read_bytes())
    key,_,_=compare(j,"NTFS",["--include-live"],lambda doc:[
        "--candidate",next(a["id"] for a in doc["candidates"] if a["file"]["key"].get("stream")=="notes")
    ],[b"notes"*13])
    deny(j,"--from-index",key)
    changed=bytearray(path.read_bytes())
    changed[changed.index(b"body"*300)]^=1
    os.chmod(root/"source",0o600)
    (root/"source").write_bytes(changed)
    deny(j,"--include-live","--from-index",key)


def btrfs(exe,root):
    j=Job(exe,root,"btrfs",pair(root,"raid1"))
    opts=["--include-live"]
    key,doc,_=compare(j,"Btrfs",opts,lambda doc:["--candidate",index(doc)["before/report"]["id"]],
                      [original()["before/report"]])
    obj=index(doc)["before/report"]["file"]["key"]["object"]
    r,b=j.run(*opts,"--from-index",key,"--object",obj)
    assert not b and r["summary"]["ambiguous_objects"]==[obj]
    r,b=j.run(*opts,"--from-index",key,"--object",obj,"--directory","home")
    assert b==[original()["home/report"]]


def ext4(exe,root):
    image=kernel_image("ext4")
    m=1<<20
    disk,_=make_table(512,"gpt",f"start=2048,size={len(image)//512},type=linux\n",size=len(image)+8*m)
    disk[m:m+len(image)]=image
    j=Job(exe,root,"ext4",bytes(disk))
    opts=["--partition",1,"--method","journal"]
    body=b"DRE-kernel-data\n"*8192+b"EndOfRecord"
    key,doc,_=compare(j,"GPT-ext4",opts,lambda doc:["--object",next(
        a["file"]["key"]["object"] for a in doc["candidates"] if a["region"]["length"]==len(body))],[body])
    deny(j,"--partition",1,"--from-index",key)
    at=m+image.index(body)+379
    gaps=[*opts,"--gap",str(at)+":73"]
    key,doc,_=compare(j,"GPT-ext4-gap",gaps,lambda doc:["--allow-partial","--object",next(
        a["file"]["key"]["object"] for a in doc["candidates"] if a["region"]["length"]==len(body))],
        [body[:379],body[452:]])
    deny(j,*opts,"--from-index",key)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1":
        raise SystemExit("isolated lab only")
    for fn in (ntfs,xfs,btrfs,ext4):
        with tempfile.TemporaryDirectory() as tmp:
            fn(Path(sys.argv[1]).resolve(),Path(tmp))

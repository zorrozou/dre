"""Inventory independent backups on the designated lab, without recovery."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import uuid

from acceptance import cli, digest
from ext4 import kernel_image
from extbackup import positions
from extmeta import block_size, crc, put16, put32, u16, u32
from former import FORMATS, OLD_ID, generate
from partitions import make_table
from restart import Job
from storage import striped
from xfsdevices import require_lab

FLAGS = ("--driver","ext4","--probe-backups")


def previous(path):
    if not os.getenv("DRE_PROBE_REFERENCE"):
        return None
    out = path.parent/"out"
    out.mkdir()
    cmd = [os.environ["DRE_RUNNER"],os.environ["DRE_OLD"],"--probe-backups",out,path]
    result = subprocess.run(cmd,check=True,capture_output=True,timeout=180)
    doc = json.loads(result.stdout)
    assert doc["complete"] and doc["scan_start"]==0 and doc["scan_end"]==doc["source_bytes"]==path.stat().st_size
    assert not list(out.iterdir())
    return doc["candidates"]


def run(exe,data,*args,old=False,denied=False,driver="ext4"):
    directory = os.environ["DRE_EVIDENCE"] if old and os.getenv("DRE_PROBE_REFERENCE") else None
    with tempfile.TemporaryDirectory(dir=directory) as tmp:
        root = Path(tmp)
        image,work,plan = root/"image",root/"work",root/"plan"
        image.write_bytes(data)
        image.chmod(0o400)
        work.mkdir()
        ref = previous(image) if old else None
        p = cli(exe,"plan","--source",image,"--work",work,"--driver",driver,"--probe-backups",*args)
        assert not p["request"].get("output") and "+backup-survey/1" in p["algorithm"]
        plan.write_text(json.dumps(p))
        cli(exe,"run","--plan",plan,"--approve","0"*64,fail=True)
        auth = ("--plan",plan,"--approve",p["id"])
        query = (exe,"query","--work",work,"--job",p["id"])
        s = cli(exe,"run",*auth,fail=denied)
        r = cli(*query)
        saved = r["summary"]
        assert not r.get("candidates") and not r.get("filesystems") and not r.get("receipts")
        assert saved["written"]==saved["delivered"]==saved["candidates"]==0
        rows = r.get("backup_layouts",[])
        survey = saved["backup_survey"]
        if denied:
            assert not rows and not survey["complete"] and saved["status"]=="budget_exhausted"
        else:
            assert s==saved==cli(*query,"--summary")
            assert survey["layouts"]==len(rows) and survey["copies"]==sum(len(row.get("copies",[])) for row in rows)
            assert survey["conflicts"]==sum(row["status"]=="conflict" for row in rows)
            assert survey["corroborated"]==sum(row["status"]=="corroborated" for row in rows)
            assert s["status"]==("completed" if survey["complete"] and not survey["conflicts"] else "partial")
            assert cli(exe,"resume",*auth)["backup_survey"]==survey
            assert cli(*query).get("backup_layouts",[])==rows
        assert image.read_bytes()==data and image.stat().st_mode&0o777==0o400
        return rows,survey,ref


def compare(rows,reference):
    if reference is None:
        return
    assert len(rows)==len(reference)
    for r in rows:
        [c] = [p for p in reference if uuid.UUID(p["uuid"]).hex==r["volume_id"] and p["block_size"]==r["block_size"]]
        assert c["status"]=={"corroborated":"supported","single":"insufficient"}[r["status"]]
        assert c["blocks_count"]*c["block_size"]==r["size"]
        assert c["evidence_count"]==len(r["copies"])
        fields = r["fields"]
        for k in ("blocks_count","blocks_per_group","first_data_block","inode_size","inodes_count","inodes_per_group",
                  "cluster_size","feature_compat","feature_incompat","feature_ro_compat"):
            assert fields[k]==c[k],(k,fields[k],c[k])
        expected = [(x["group"],x["block"],x["offset"]) for x in c["evidence"]]
        got = [(x["slot"],x["offset"]//r["block_size"],x["offset"]) for x in r["copies"]]
        assert got==expected


def reformat(exe,name,raw):
    rows,s,ref = run(exe,raw,old=True)
    assert s["complete"] and s["conflicts"]==0
    ident = uuid.UUID(OLD_ID)
    [old] = [x for x in rows if x["volume_id"]==ident.hex]
    assert old["block_size"]==4096 and old["size"]==len(raw) and "primary" not in old
    surviving = []
    # create-former.sh uses 8192 blocks/group, sparse_super and 384 MiB.
    for group in (1,3,5,7,9):
        at = group*8192*4096
        header = raw[at:at+1024]
        if header[104:120]==ident.bytes and crc(header[:1020])==u32(header,1020):
            assert u16(header,90)==group
            surviving.append(dict(slot=group,offset=at,length=1024,page_sha256=digest(header)))
    assert old["copies"]==surviving
    assert old["status"]==("corroborated" if len(surviving)>=2 else "single")
    if name=="ext4":
        [current] = [r for r in rows if "primary" in r]
        assert current["block_size"]==1024 and current["primary"]["offset"]==1024
        assert current["primary"]["page_sha256"]==digest(raw[1024:2048])
        assert current["volume_id"]!=old["volume_id"] and current["layout_sha256"]!=old["layout_sha256"]
        assert current["status"]=="corroborated" and len(rows)==2
    else:
        assert rows==[old]
    compare(rows,ref)
    print("ET06b survey",name,"old slots",[x["slot"] for x in surviving],"total",s["copies"],
          "corroborated",s["corroborated"],"baseline",ref is not None,flush=True)


def control(exe,raw):
    b = block_size(raw)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        image = root/"disk"
        image.write_bytes(raw)
        image.chmod(0o400)
        copies = positions(image,b)
        assert [g for g,_ in copies]==[1,3,5,7,9]
        work,out = root/"work",root/"out"
        work.mkdir()
        out.mkdir()
        for opts in (("--output",out),("--max-write","1"),("--method","backup"),("--include-live",),
                     ("--list-only",),("--save-index",),("--inspect-allocation","0:1024"),
                     ("--probe-block-sizes","1024"),("--find-volumes",),("--layout",),
                     ("--prior-block-size","4096"),("--allow-partial",),("--driver","xfs"),("--check-stream","gzip")):
            cli(exe,"plan","--source",image,"--work",work,*FLAGS,*opts,fail=True)
        cli(exe,"plan","--source",image,"--work",work,"--driver","ntfs","--probe-backups",fail=True)
        assert not list(work.iterdir()) and not list(out.iterdir())
    rows,s,ref = run(exe,raw,old=True)
    compare(rows,ref)
    [row] = rows
    assert s["complete"] and row["primary"]["slot"]==0 and row["status"]=="corroborated"
    assert [(c["slot"],c["offset"]) for c in row["copies"]]==copies
    for c in [row["primary"],*row["copies"]]:
        pos = c["offset"]
        assert c["page_sha256"]==digest(raw[pos:pos+1024])
    # Move a valid header to a wrong address. It cannot create another replica.
    def patch(changes):
        data = bytearray(raw)
        for pos,value in changes:
            data[pos:pos+len(value)] = value
        return bytes(data)
    first = copies[0][1]
    one = raw[first:first+1024]
    assert run(exe,patch([(first+8192,one)]))[0]==rows
    bad = bytearray(one)
    bad[30] ^= 1
    assert run(exe,patch([(first,bad)]))[1]["copies"]==4
    bad = bytearray(one)
    put16(bad,90,3)
    put32(bad,1020,crc(bad[:1020]))
    assert run(exe,patch([(first,bad)]))[1]["copies"]==4
    for offset in (104,0x270):
        other = bytearray(one)
        other[offset] ^= 1
        put32(other,1020,crc(other[:1020]))
        split,summary,_ = run(exe,patch([(first,other)]))
        assert len(split)==2 and summary["copies"]==5
        if offset==104:
            assert summary["corroborated"]==1 and split[1]["status"]=="single"
        else:
            assert summary["conflicts"]==2 and summary["corroborated"]==0
    zero = [(addr,bytes(1024)) for _,addr in copies]
    assert run(exe,patch(zero))[0][0]["status"]=="primary_only"
    assert run(exe,patch(zero[:-1]))[0][0]["status"]=="single"
    assert not run(exe,patch(zero+[(1024,bytes(1024))]))[0]
    incomplete,partial,_ = run(exe,raw,"--gap",f"{first+19}:1")
    assert partial["copies"]==4 and not partial["complete"] and incomplete[0]["copies"]==row["copies"][1:]
    assert run(exe,raw,"--read",f"0:{len(raw)-1}")[0]==[]
    run(exe,raw,"--max-candidates",5,denied=True)
    run(exe,raw,"--max-read",len(raw)+1024,denied=True)
    shifted = b"!"*513+raw+b"?"*301
    assert not run(exe,shifted)[0]
    assert run(exe,shifted,"--read",f"513:{len(raw)}")[0]==rows
    part = 1<<20
    disk,_ = make_table(512,"gpt",f"start=2048,size={len(raw)//512},type=linux\n",len(raw)+2*part)
    disk[part:part+len(raw)] = raw
    assert run(exe,bytes(disk),"--partition",1)[0]==rows
    missing,s,_ = run(exe,bytes(disk),"--partition",2)
    assert not missing and not s["complete"]
    print("ET06b survey controls, conflicts, caps, short grant, 513 origin and GPT passed",flush=True)
    return rows


def restart(exe,worker,raw,expected):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = striped(root,raw,1<<20,4)
        for stage in ("created","backup-survey","done"):
            j = Job(exe,worker,root/stage,spec,FLAGS)
            p = cli(exe,"plan","--storage",j.spec,"--work",j.work,*FLAGS)
            (j.root/(p["id"]+".json")).write_text(json.dumps(p))
            before = j.stop(p,stage)
            if stage!="done":
                assert not before.get("backup_layouts") and not before["summary"]["backup_survey"]["complete"]
            for _ in range(2):
                j.call("resume",p)
                r = j.report(p)
                assert r["backup_layouts"]==expected and not list(j.out.iterdir())
                assert not r.get("candidates") and not r.get("receipts")
    print("ET06b survey four members and three process exits passed",flush=True)


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    raw = kernel_image("ext4-sparse4")
    restart(exe,Path(os.environ["DRE_RESTART_TEST"]),raw,control(exe,raw))
    for name in FORMATS:
        reformat(exe,name,generate(name)[0])

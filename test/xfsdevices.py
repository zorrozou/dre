"""Fresh XFS log and data members, unprivileged recovery after unmount."""
from contextlib import contextmanager
import gzip
import hashlib
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile

from acceptance import cli
from extmeta import crc
from storage import MIB, storage_job

CURRENT_XFS = "73"
LOG = 128*MIB
SIZE = 1024*MIB


def originals(mode):
    name,n,step = ("rt",40,13001) if mode in ("rt","both") else ("d",50,2003)
    return {f"{name}/f{i}": hashlib.shake_256(f"{name}/f{i}".encode()).digest(step*i)
            for i in range(1,n+1)}


def require_lab():
    if (not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1"
            or os.getenv("DRE_PRIVATE_MOUNT")!="1"):
        raise SystemExit("Use an unprivileged user on the designated lab")


@contextmanager
def retained_case(mode):
    """Keep only the synthetic inputs of a failed, unmounted lab fixture."""
    require_lab()
    with tempfile.TemporaryDirectory() as temp:
        try:
            yield Path(temp)
        except Exception as exc:
            directory=os.environ.get("DRE_XFS_EVIDENCE")
            if directory:
                try:
                    save_case(Path(directory),mode,Path(temp))
                except Exception as failure:
                    exc.add_note("XFS sample retention failed: "+str(failure))
            raise


def save_case(directory,mode,root):
    require_lab()
    assert mode.isascii() and mode.isalnum()
    assert directory.is_absolute() and directory.is_dir() and not directory.is_symlink()
    assert directory.stat().st_uid==os.geteuid() and directory.stat().st_mode&0o077==0
    target=Path(tempfile.mkdtemp(dir=directory,prefix=mode+"-"))
    for name in ("aliases","positions","parents","targets","exchange","image"):
        src=root/name
        if name!="image" and not src.exists():continue
        assert src.is_file() and not src.is_symlink()
        size=src.stat().st_size
        assert (size==SIZE if name=="image" else size<=1<<20)
        checksum=hashlib.sha256()
        with src.open("rb") as a,gzip.open(target/(name+".gz"),"xb",compresslevel=1) as b:
            while data:=a.read(1<<20):
                checksum.update(data)
                b.write(data)
        print("XFS saved fixture",mode,name,checksum.hexdigest(),flush=True)


def create(root, mode):
    require_lab()
    assert mode in (
        "log", "clean", "rt", "both", "mixed",
        "span", "released", "ordinary", "interleaved", "xstaged",
        "xstageedges", "xstagedall", "xreserve", "xdeferred", "xphys", "xphysmulti",
        "xparent","xparent1k","xparent4k",
        "xparenttree","xparenttree1k","xparenttree4k",
        "xparenttreeextra","xparenttreeextra1k","xparenttreeextra4k",
        "xexchange","xexchange1k","xexchange4k",
        "xcut", "xcutmix", "xcutreuse", "xattr", "xattr1k",
        "xattrmany", "xleaf", "xleaf1k", "xleaf4k", "xnode", "xnode1k", "xnode4k", "xnodedeep1k", "xbma", "xbma1k", "xbma4k", "xlinks",
        "xlinks1k", "xlinks4k", "xalias", "xalias1k", "xalias4k",
        "xaliasblock", "xaliasblock1k", "xaliasblock4k", "xaliasagain", "xaliasblockagain4k",
        "xaliasempty", "xaliasblockempty1k", "xaliasblockempty4k", "xaliasallocated", "xaliasstaggered", "xaliasinitial1k",
        "xaliasinitial", "xaliasinitial4k", "xaliasblockinitial1k", "xaliasblockinitial", "xaliasblockinitial4k",
        "xaliaslast1k", "xaliaslast", "xaliaslast4k", "xaliasblocklast1k", "xaliasblocklast",
        "xaliasblocklast4k", "xaliasheld", "xaliasheld1k", "xaliasheld4k", "xaliasblockheld",
        "xaliasblockheld1k", "xaliasblockheld4k", "refsmall", "refdeep", "ref1k",
        "refremoved", "rmap1k", "rmap4k", "rmapgone", "rmapalias",
        "xaliasblockrepeat1k", "xaliasblockrepeat", "xaliasblockrepeat4k", "xaliasblockagainlast1k", "xaliasblockagainlast",
        "xaliasblockagainlast4k", "xaliasrepeat1k", "xaliasrepeat", "xaliasrepeat4k", "xaliasagainlast1k",
        "xaliasagainlast", "xaliasagainlast4k",
        "xaliasnode", "xaliasnode1k", "xaliasnode4k",
        "xaliasgrow", "xaliasgrow1k", "xaliasgrow4k",
        "xaliasnodeheld", "xaliasnodeheld1k", "xaliasnodeheld4k",
        "xaliasgrownodeheld", "xaliasgrownodeheld1k", "xaliasgrownodeheld4k",
        "xaliasleaf", "xaliasleaf1k", "xaliasleaf4k",
        "xaliasleafheld", "xaliasleafheld1k", "xaliasleafheld4k",
        "xaliasgrowheld", "xaliasgrowlast", "xaliasblockgrowheld", "xaliasblockgrowlast",
        "xaliasgrowheld1k", "xaliasgrowlast1k", "xaliasblockgrowheld1k", "xaliasblockgrowlast1k",
        "xaliasgrowheld4k", "xaliasgrowlast4k", "xaliasblockgrowheld4k", "xaliasblockgrowlast4k",
        "xaliasleaflast", "xaliasleaflast1k", "xaliasleaflast4k",
    )
    script = Path(__file__).with_name("create-xfs-members.sh")
    parts = [("image",SIZE)]
    if mode in ("log","clean","both"):
        parts.append(("log",LOG))
    if mode in ("rt","both","mixed","span","released"):
        parts.append(("rt",SIZE))
    with tempfile.TemporaryFile() as f:
        p = subprocess.run(["sudo","-n","unshare","--mount","--propagation","private",
                            "/bin/bash","-s","--",mode],input=script.read_bytes(),
                           stdout=f,stderr=subprocess.PIPE,timeout=120)
        assert p.returncode==0,p.stderr[-500:]
        if mode.startswith("xparent"):
            observations = [row.split(b" ", 1)[1] for row in p.stderr.splitlines() if row.startswith(b"DRE_PARENT ")]
            assert len(observations) == 12
            (root/"parents").write_bytes(b"\n".join(observations)+b"\n")
        if mode.startswith("xparenttreeextra"):
            targets = [row.split(b" ", 1)[1] for row in p.stderr.splitlines() if row.startswith(b"DRE_PARENT_TARGET ")]
            assert len(targets) == 3
            (root/"targets").write_bytes(b"\n".join(targets)+b"\n")
        if mode.startswith("xexchange"):
            observations=[row.split(b" ",1)[1] for row in p.stderr.splitlines() if row.startswith(b"DRE_EXCHANGE ")]
            assert len(observations)==11
            (root/"exchange").write_bytes(b"\n".join(observations)+b"\n")
        if mode.startswith("xalias"):
            rows=[row for row in p.stderr.splitlines() if row.startswith(b"DRE_ALIAS ")]
            assert len(rows)==5
            (root/"aliases").write_bytes(b"\n".join(rows)+b"\n")
        if mode.startswith("xlinks"):
            rows=[line for line in p.stderr.splitlines() if line.startswith(b"DRE_LINK ")]
            assert len(rows)==13
            (root/"links").write_bytes(b"\n".join(rows)+b"\n")
        if mode in ("xbma","xbma1k","xbma4k","xnode","xnode1k","xnode4k","xnodedeep1k","xattr","xattr1k","xattrmany","xleaf","xleaf1k","xleaf4k"):
            rows=[line for line in p.stderr.splitlines() if line.startswith((b"DRE_ATTR ",b"DRE_VALUE "))]
            assert len(rows)==(188 if mode=="xbma1k" else 68 if mode.startswith("xbma") else 315 if mode=="xnodedeep1k" else 73 if mode.startswith("xnode") else 152 if mode=="xattrmany" else 8 if mode.startswith("xleaf") else 15)
            (root/"attributes").write_bytes(b"\n".join(rows)+b"\n")
        if mode in ("refsmall","refdeep","ref1k","refremoved","rmap1k","rmap4k","rmapgone","rmapalias"):
            rows=[line for line in p.stderr.splitlines() if line.startswith(b"DRE_SHARED ")]
            assert 3<=len(rows)<=6144
            (root/"shares").write_bytes(b"\n".join(rows)+b"\n")
        if mode in ("ordinary","interleaved","xstaged","xstageedges","xstagedall","xreserve","xdeferred","xphys","xphysmulti","xcut","xcutmix","xcutreuse"):
            truth = [line for line in p.stderr.splitlines() if line.startswith(b"DRE_RANGE ")]
            assert len(truth)==240
            (root/"positions").write_bytes(b"\n".join(truth)+b"\n")
        if mode=="xcutreuse":
            later=[line for line in p.stderr.splitlines() if line.startswith(b"DRE_LATER ")]
            assert 0<len(later)<=32
            (root/"later").write_bytes(b"\n".join(later)+b"\n")
        assert f.tell()==sum(n for _,n in parts)
        f.seek(0)
        for name,n in parts:
            path = root/name
            with path.open("xb") as dst:
                subprocess.run(["dd","bs=1M",f"count={n//MIB}","conv=sparse","status=none"],
                               stdin=f,stdout=dst,check=True,timeout=60)
            assert path.stat().st_size==n
            path.chmod(0o400)


def spec(root, log="log", missing=False, *, rt=None, missing_rt=False):
    doc = dict(members=[dict(id="main",path=str(root/"image"))],views=[],target="main")
    if log:
        member = dict(id="journal",role="xfs-log")
        if missing:
            member.update(missing_bytes=LOG)
        else:
            member.update(path=str(root/log))
        doc["members"].append(member)
        doc["attachments"] = [dict(id="wal",view="journal",role="xfs-log")]
    if rt:
        member = dict(id="realtime",role="xfs-rt")
        if missing_rt:
            member.update(missing_bytes=SIZE)
        else:
            member.update(path=str(root/rt))
        doc["members"].append(member)
        doc.setdefault("attachments",[]).append(dict(id="fast",view="realtime",role="xfs-rt"))
    return doc


def trial(exe, root, doc, *args):
    with tempfile.TemporaryDirectory(dir=root) as tmp:
        return storage_job(exe,Path(tmp),doc,["--driver","xfs",*args])


def listing(exe,root,doc,*args,invalid=False):
    with tempfile.TemporaryDirectory(dir=root) as tmp:
        work = Path(tmp)
        path = root/"plan.json"
        path.write_text(json.dumps(doc))
        p = cli(exe,"plan","--storage",path,"--work",work,"--list-only","--driver","xfs",*args,fail=invalid)
        if invalid:
            assert not list(work.iterdir())
            return
        path.write_text(json.dumps(p))
        s = cli(exe,"run","--plan",path,"--approve",p["id"])
        assert s["list_only"] and not s["delivered"] and not s["written"]
        return cli(exe,"query","--job",p["id"],"--work",work)


def validate(report, bodies, mode, *, paths=True):
    files = originals(mode)
    assert sorted(bodies)==sorted(files.values()), (len(bodies),str(report["filesystems"])[:470])
    assert len(report["receipts"])==len(report["candidates"])==len(files)
    reverse = {b:name for name,b in files.items()}
    labels = {r["candidate_id"]:reverse[b] for r,b in zip(report["receipts"],bodies,strict=True)}
    for c in report["candidates"]:
        row = c["file"]
        assert row["status"]=="deleted" and c["grade"]=="mapped"
        assert row["key"]["snapshot"].startswith("xlog-")
        if mode!="rt":
            assert any(v["check"]=="external XFS log" and v["result"]=="bound"
                       and "member wal" in v["reason"] for v in c["evidence"])
        if mode in ("rt","both"):
            assert any(v["check"]=="XFS realtime" and v["result"]=="supplied" and
                       "member fast" in v["reason"] for v in c["evidence"])
            assert all(run.get("member")=="fast" for run in row["runs"])
        if mode=="log":
            assert any(v["result"]=="pending retirement" for v in c["evidence"])
        if paths:
            l, = row["links"]
            assert l["path"]==labels[c["id"]] and l["visibility"]=="deleted" and not l["proven"],l
    print("XF06",mode,"verified",len(files),"objects",sum(map(len,bodies)),"bytes",
          sum(bool(x["file"].get("links")) for x in report["candidates"]),"names",flush=True)


def headers(log):
    with log.open("rb") as f:
        while True:
            pos = f.tell()
            b = f.read(512)
            if len(b)<512 or b[:4]!=bytes.fromhex("feedbabe") or b[4:8]==bytes(4):
                return
            n = int.from_bytes(b[12:16],"big")
            assert n>0 and n<=32768
            yield pos,b+f.read(n)


def write_at(path, at, body):
    path.chmod(0o600)
    with path.open("r+b") as f:
        f.seek(at)
        f.write(body)
    path.chmod(0o400)


def seal_xlog(record):
    sizes = [size for size in (324,328)
             if crc(record[:32]+bytes(4)+record[36:size]+record[512:])^0xffffffff==
             int.from_bytes(record[32:36],"little")]
    size, = sizes
    def renewed(data):
        data[32:36] = bytes(4)
        struct.pack_into("<I",data,32,crc(data[:size]+data[512:])^0xffffffff)
    return renewed


def log_faults(exe,root):
    def deny(doc,reason):
        r = listing(exe,root,doc)
        assert not r.get("candidates") and reason in str(r["filesystems"]),str(r["filesystems"])[:490]
    for doc in (spec(root,None),spec(root,missing=True)):
        deny(doc,"unavailable")
    short = root/"short"
    short.write_bytes(bytes(4096))
    deny(spec(root,"short"),"truncated")
    for ident,role in [("wal","data"),("data","xfs-log"),("wal","ext4-journal")]:
        doc = spec(root)
        doc["attachments"][0].update(id=ident,role=role)
        listing(exe,root,doc,invalid=True)
    doc = spec(root)
    doc["members"].append(dict(id="two",missing_bytes=LOG))
    doc["attachments"].append(dict(id="two",role="xfs-log",view="two"))
    listing(exe,root,doc,invalid=True)
    log = root/"log"
    chain = list(headers(log))
    pos,head = chain[-1]
    refresh = seal_xlog(head)
    assert len(chain)>=3 and pos>1024
    doc = spec(root)
    doc["members"][1]["gaps"]=[dict(offset=pos+513,length=1)]
    deny(doc,"unreadable")
    doc = spec(root)
    for label,offset,why in [("uuid",304,"UUID mismatch"),("crc",700,"corrupt transaction"),
                             ("sector",23,"sector or cycle"),("tail",31,"active log tail"),
                             ("previous",39,"predecessor")]:
        changed = bytearray(head)
        changed[offset] ^= 1
        if label in ("previous","tail"):
            refresh(changed)
        write_at(log,pos,changed)
        deny(doc,why)
        write_at(log,pos,head)
    r = listing(exe,root,doc,"--directory","d")
    assert not any(c["disposition"]=="listed" for c in (r["candidates"] or []))
    print("XF06 external log missing, truncated, gap, conflicting roles, wrong UUID, CRC, sector, tail, predecessor and path grants",flush=True)


def conflict(exe,root,report):
    image = root/"image"
    target = report["candidates"][0]
    no = int(target["file"]["key"]["object"])
    with image.open("rb") as f:
        sb = f.read(512)
        assert sb[123]==3 and int.from_bytes(sb[104:106],"big")==512
        agsize = int.from_bytes(sb[84:88],"big")
        group,relative = divmod(no,1<<(sb[123]+sb[124]))
        pos = group*agsize*4096+relative*512
        f.seek(pos)
        item = f.read(512)
    assert int.from_bytes(item[152:160],"big")==no
    for index in (95,151,63,189):
        changed = bytearray(item)
        changed[index] ^= 1
        changed[100:104] = bytes(4)
        struct.pack_into("<I",changed,100,crc(changed)^0xffffffff)
        write_at(image,pos,changed)
        r = listing(exe,root,spec(root),"--include-live")
        assert len(r["candidates"])==49 and all(int(c["file"]["key"]["object"])!=no
                                                for c in r["candidates"])
        assert "without a matching committed preimage" in str(r["filesystems"])
        write_at(image,pos,item)
    print("XF06 changed generation, birth, length and extent retain the other 49 only",flush=True)


def volume_set(root,mode):
    from lvm import group, volume, stripe, pv, PE, START
    inputs = [("body","image",SIZE)]
    if mode!="rt":
        inputs.append(("wal","log",LOG))
    if mode in ("rt","both"):
        inputs.append(("fast","rt",SIZE))
    size = sum(n for _,_,n in inputs)+4*MIB
    spec = dict(members=[],views=[],target="body",attachments=[])
    lvs,offsets = [],{}
    offset = 0
    for name,source,n in inputs:
        offsets[source] = START+offset
        lvs.append(volume(name,[stripe(0,n//PE,[("pv0",offset//PE)])]))
        spec["views"].append(dict(id=name,kind="lvm2",length=n,inputs=["disk"],lvm=dict(lv=name)))
        if name!="body":
            role = "xfs-log" if name=="wal" else "xfs-rt"
            spec["attachments"].append(dict(id=name,role=role,view=name))
        offset += n
    path = pv(root,"pvol",0,group(count=1,lvs=lvs,dev=size),dev=size)
    path.chmod(0o600)
    with path.open("r+b") as dst:
        for _,source,n in inputs:
            with (root/source).open("rb") as f:
                for k in range(0,n,MIB):
                    data = f.read(MIB)
                    if data != bytes(MIB):
                        dst.seek(offsets[source]+k)
                        dst.write(data)
    path.chmod(0o400)
    spec["members"].append(dict(id="disk",path=str(path)))
    return spec,offsets


def stacked(exe,root,mode):
    doc,offsets = volume_set(root,mode)
    r,b = trial(exe,root,doc)
    validate(r,b,mode)
    assert len(r["lvm_assemblies"])==len(offsets)
    assert len({v["inventory_digest"] for v in r["lvm_assemblies"]})==1
    for c in r["candidates"]:
        for z in c["content"]:
            pos = z["offset"]
            run, = [p for p in c["file"]["runs"] if p["offset"]<=pos<p["offset"]+p["length"]]
            base = offsets["image" if run["member"]=="data" else "rt"]
            assert z["source_id"]=="disk" and z["physical"]==base+run.get("physical",0)+pos-run["offset"]
    print("IT02 S28",mode,"different LVs in the same VG, offsets and contents verified",flush=True)


def directory_faults(exe,root):
    log = root/"log"
    for pos,good in headers(log):
        unfolded = bytearray(good)
        for chunk in range(len(good)//512-1):
            word = (1+chunk)*512
            unfolded[word:word+4] = good[44+chunk*4:48+chunk*4]
        if b"XDB3" in unfolded[512:]:
            start = unfolded.index(b"XDB3",512)
            break
    else:
        raise AssertionError("no logged block directory")
    refresh = seal_xlog(good)
    assert unfolded[start+105:start+107]==b"f1"
    for label,idx in [("name",105),("owner",47),("parent",87),("tag",111)]:
        changed = bytearray(good)
        # Address the original first word through cycle restoration.
        where = start+idx
        if where%512<4:
            where = 44+4*(where//512-1)+where%512
        changed[where] ^= 1
        refresh(changed)
        write_at(log,pos,changed)
        r = listing(exe,root,spec(root))
        assert len(r["candidates"])==50, (label,r["filesystems"])
        assert not any(c["file"].get("links") for c in r["candidates"]),label
        assert "removed XFS directory" in str(r["filesystems"])
        write_at(log,pos,good)
    print("XF07 checksummed log with wrong name, owner, parent or entry tag withheld names",flush=True)


def allocation(exe,root,report):
    from allocation import checked
    pos = report["candidates"][0]["file"]["runs"][0]["physical"]
    r,b = trial(exe,root,spec(root),"--inspect-allocation",f"{pos}:4096","--allocation-history")
    a = checked(r,"xfs",pos,4096)
    assert not b and a["free_bytes"]==4096
    assert any(v["kind"]=="claim" and v["source"].startswith("XFS log") for v in a["evidence"]),a["evidence"]
    print("XF06 allocation current free and earlier claim from separate XFS log",flush=True)


def main(exe):
    for mode in ("log","clean"):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            create(root,mode)
            r,b = trial(exe,root,spec(root))
            validate(r,b,mode)
            assert all(z.get("source_id")=="main" for c in r["candidates"] for z in c["content"])
            if mode=="log":
                stacked(exe,root,mode)
                log_faults(exe,root)
                conflict(exe,root,r)
                assert "no log replay" in str(r["candidates"])
            else:
                assert r["summary"]["status"]=="completed"
                directory_faults(exe,root)
                allocation(exe,root,r)


if __name__=="__main__":
    require_lab()
    main(Path(sys.argv[1]).resolve())

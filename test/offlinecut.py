"""Create two isolated, never-mounted, fresh regular images for the cut example."""
import json
import hashlib
import os
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory


def run(*args):
    return subprocess.check_output(args,stderr=subprocess.STDOUT,stdin=subprocess.DEVNULL,
        env=dict(os.environ,LC_ALL="C"),timeout=30).decode(errors="replace")


def fresh(root,name):
    path=root/name
    with path.open("xb") as f:
        f.truncate(512<<20)
    assert path.is_file() and not path.is_symlink() and path.stat().st_nlink==1
    return path


def gfs(root):
    path=fresh(root,"gf.img")
    run("mkfs.gfs2","-K","-O","-b","4096","-j","3","-J","8","-p","lock_dlm","-t","dre:disposable",path)
    # The independent formatter suite opens even -p in read/write mode.
    with path.open("rb") as f:
        before=hashlib.file_digest(f,"sha256").digest()
    get=lambda x:run("gfs2_edit","-p",x,path)
    uuid=re.search(r"\buuid\s+([\da-fA-F-]+)",get("sb"))[1]
    active={int(j):int(i,16) for j,i in re.findall(r"journal(\d+):\s+0x([a-fA-F0-9]+)\s+8MB clean",get("journals"))}
    index={int(n):int(i) for i,n in re.findall(r"\d+/(\d+) \(0x[a-f0-9]+/0x[a-f0-9]+\).*File\s+journal(\d+)",get("jindex"))}
    assert active==index and set(index)=={0,1,2}
    logs=[]
    for slot in range(3):
        lines=[s for s in get(f"journal{slot}").splitlines() if "Log header:" in s]
        assert len(lines)==2048 and all("UNMOUNT/USERSPACE" in s for s in lines)
        pages=[]
        seqs=[]
        for i,s in enumerate(lines):
            addr,idx,seq,logical=re.search(r"^0x(\w+).*j\+\s*(\w+).*seq: 0x(\w+).*blk: 0x(\w+)",s).groups()
            assert int(idx,16)==i==int(logical,16)
            pages.append(int(addr,16))
            seqs.append(int(seq,16))
        assert len(set(pages))==len(pages) and sorted(seqs)==list(range(2048))
        logs.append(dict(inode=index[slot],slot=slot,pages=pages,rank=max(seqs)))
    path.chmod(0o400)
    with path.open("rb") as f:
        assert before==hashlib.file_digest(f,"sha256").digest()
    return dict(domain=uuid,kind="gf",logs=logs)


def ocfs(root):
    path=fresh(root,"oc.img")
    run("mkfs.ocfs2","-q","-b","4096","-C","4096","-L","DRE_TEST","-M","local","-N","3","-J","size=8M","-F",path)
    path.chmod(0o400)
    get=lambda x:run("debugfs.ocfs2","-R",x,path)
    stats=get("stats")
    uuid=re.search(r"UUID:\s+(\w+)",stats)[1]
    assert "Max Node Slots: 3" in stats and "Mount Count: 0" in stats
    assert not re.search(r"^\s*\d+\s+\d+",get("slotmap"),re.M)
    index={int(n):int(i) for i,n in re.findall(r"^\s*(\d+)\s+.*journal:(\d+)",get("ls -l //"),re.M)}
    assert set(index)=={0,1,2}
    logs=[]
    for slot in range(3):
        stat=get(f"stat //journal:{slot:04d}")
        assert int(re.search(r"Inode:\s+(\d+)",stat)[1])==index[slot]
        assert "Recovery Generation: 0" in stat and "Valid System Journal" in stat
        assert re.search(r"Journal Flags:\s*\n",stat)
        page=int(re.search(r"^\s*0\s+0\s+2048\s+(\d+)\s+0x0",stat,re.M)[1])
        header=get(f"logdump {slot}")
        assert "Journal UUID: "+uuid in header and "Error: 0" in header
        assert "First Commit ID: 1" in header and "Blocksize: 4096" in header and "Total Blocks: 2048" in header
        # Rank zero is a lab fact from this fresh, never mounted volume.
        # It is not inferred from an arbitrary JBD2 start field.
        logs.append(dict(inode=index[slot],slot=slot,pages=[page],rank=0))
    return dict(domain=uuid,kind="oc",logs=logs)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise RuntimeError("only in an unprivileged designated lab")
    with TemporaryDirectory() as d:
        root=Path(d).resolve()
        groups=[gfs(root),ocfs(root)]
        (root/"manifest").write_text(json.dumps(groups))
        subprocess.run(["go","test","-count=1","-v","-run","^TestOfflineCut$","./examples/cut"],
                       check=True,timeout=90,env=dict(os.environ,DRE_CUT_DIRECTORY=d))

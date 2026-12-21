"""Read only the optional, public, small OpenZFS upgrade fixtures.
Never import a pool. Never use device paths embedded in a label.
"""
import bz2
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory

from offlinecut import run


def copy(root,source,name):
    archive=source/("zfs-pool-"+name+".dat.bz2")
    assert archive.is_file() and not archive.is_symlink() and archive.stat().st_size<1048576
    dest=root/name
    with bz2.open(archive) as src,dest.open("xb") as fd:
        for _ in range(16384):
            b=src.read(4096)
            assert len(b)==4096
            if b==bytes(4096):
                fd.seek(len(b),1)
            else:
                fd.write(b)
        assert not src.read(1)
        fd.truncate(64<<20)
    dest.chmod(0o400)
    return dest


def label(path,n):
    s=run("zdb","-lu",path)
    def number(field):
        return int(re.search("^    "+field+r": (\d+)\s*$",s,re.M)[1])
    assert number("version")==n and re.search(r"^\s+ashift: 9\s*$",s,re.M)
    top=number("top_guid")
    assert re.search(r"^\s*labels = 0 1 2 3\s*$",s,re.M)
    children=[int(x) for x in re.findall(r"^            guid: (\d+)",s,re.M)]
    roots=[]
    for item in s.split("Uberblock[")[1:]:
        index=int(item.split("]")[0])
        tx=int(re.search(r"\btxg = (\d+)\b",item)[1])
        bp=re.search(r"^\s*bp = (.*)$",item,re.M)[1]
        assert "fletcher4" in bp and "unencrypted" in bp and "contiguous" in bp
        locs=[int(x,16) for x in re.findall(r"DVA\[\d+\]=<0:([0-9a-f]+):[0-9a-f]+>",bp)]
        ck=[int(x,16) for x in bp.split("cksum=")[1].split(":")]
        assert 0<len(locs)<=3 and len(ck)==4
        roots.append(dict(index=index,tx=tx,locations=locs,check=ck))
    root=max(roots,key=lambda v:v["tx"])
    assert root["tx"]==number("txg")
    return dict(name=path.name,version=n,pool=number("pool_guid"),top=top,
                member=number("guid"),children=children,root=root)


def digest(path):
    with path.open("rb") as fd:
        return hashlib.file_digest(fd,"sha256").digest()


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise RuntimeError("only in an unprivileged designated lab")
    source=Path(os.environ["DRE_ZPOOL_FIXTURES"]).resolve(strict=True)
    with TemporaryDirectory() as d:
        root=Path(d).resolve()
        groups=[]
        before={}
        for n,mirror in [(i,False) for i in range(1,16)]+[(i,True) for i in range(1,4)]:
            members=[]
            for suffix in (("mirror1","mirror2","mirror3") if mirror else ("",)):
                path=copy(root,source,"v"+str(n)+suffix)
                before[path]=digest(path)
                members.append(label(path,n))
            first=members[0]
            assert all(all(m[k]==first[k] for k in ("version","pool","top","children","root")) for m in members)
            assert len(set(m["member"] for m in members))==len(members)
            assert (first["children"] if mirror else [first["top"]])==[m["member"] for m in members]
            groups.append(members)
        (root/"groups").write_text(json.dumps(groups))
        res=subprocess.run(["go","test","-count=1","-v","-run","^TestZpool$","./examples/pointers"],
                           stdout=subprocess.PIPE,text=True,timeout=120,
                           env=dict(os.environ,DRE_ZPOOL_DIRECTORY=str(root)))
        print(res.stdout)
        res.check_returncode()
        assert "BP copies=" in res.stdout
        assert all(before[path]==digest(path) for path in before)
        print("BP checked",len(groups),"pools",len(before),"files unchanged")

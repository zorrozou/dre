"""Build a Classic HFS collation oracle on new regular files, not host paths."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
from tempfile import TemporaryDirectory


def digest(path):
    with path.open("rb") as fd:
        return hashlib.file_digest(fd,"sha256").digest()


def exercise(root):
    env=dict(os.environ,LC_ALL="C",HOME=str(root))
    def call(*args,check=True):
        return subprocess.run(args,cwd=root,env=env,timeout=15,check=check,stdin=subprocess.DEVNULL,
                              stdout=subprocess.PIPE,stderr=subprocess.PIPE)
    path=root/"new.img"
    item=root/"payload"
    with path.open("xb") as fd:
        fd.truncate(16<<20)
    call("hformat","-l","Classic",path)
    try:
        call("hmkdir",":keys")
        call("hmkdir",":names")
        # Infer byte equivalence from successful reads of previously stored
        # markers. The compound names below are a separate holdout.
        owner={}
        for c in range(32,256):
            if c in b":?*{}[]\\" or c==127:
                continue
            marker=b":keys:Q"+bytes([c])+b"R"
            old=call("hcopy","-r",marker,"-",check=False)
            if old.returncode==0:
                assert len(old.stdout)==1 and old.stdout[0] in owner
                owner[c]=old.stdout[0]
            else:
                assert b"no such file" in old.stderr,(c,old.stderr)
                item.write_bytes(bytes([c]))
                call("hcopy","-r",item,marker)
                assert call("hcopy","-r",marker,"-").stdout==bytes([c])
                owner[c]=c
        keys=call("hls","-1",":keys").stdout.split(b"\n")[:-1]
        assert all(len(k)==3 and k[0]==81 and k[2]==82 for k in keys)
        assert {k[1] for k in keys}==set(owner.values())
        names=["Café","Zürich","Straße","Æther","Ωméga","€","ﬁles","A/B","Résumé","Zoo1","res","rés",
               "Coop","Côte","æon","a_8","abc","ABCd","Zz","école","Œil","noël","Öl","open","one","foo","bar"]
        originals={}
        for i,text in enumerate(names):
            raw=text.encode("mac_roman")
            item.write_bytes(bytes([i+11])*73)
            call("hcopy","-r",item,b":names:"+raw)
            originals[raw]=item.read_bytes()
        listing=call("hls","-1",":names").stdout.split(b"\n")[:-1]
        assert set(listing)==set(originals) and len(listing)==len(names)
        for name,body in originals.items():
            assert call("hcopy","-r",b":names:"+name,"-").stdout==body
        for alias,name in (("CAFÉ","Café"),("café","Café"),("ÆTHER","Æther"),("ZÜRICH","Zürich")):
            assert call("hcopy","-r",(":names:"+alias).encode("mac_roman"),"-").stdout==originals[name.encode("mac_roman")]
        assert call("hcopy","-r",":names:StraSSe","-",check=False).returncode!=0
    finally:
        call("humount")
    path.chmod(0o400)
    before=digest(path)
    # hfsutils may populate reserved fields. Only the freshly created
    # check copy can be normalized by the external utility.
    copy=root/"check.img"
    with path.open("rb") as src,copy.open("xb") as dst:
        shutil.copyfileobj(src,dst)
    checked=call("fsck.hfs","-n",copy,check=False)
    if checked.returncode!=0:
        assert b"Reserved fields" in checked.stdout+checked.stderr
        call("fsck.hfs","-y",copy,check=False)
    copy.chmod(0o400)
    checked=call("fsck.hfs","-n",copy,check=False)
    assert checked.returncode==0,(checked.stdout+checked.stderr)[-512:]
    assert digest(path)==before
    # Listing programs can reorder names even with options intended for
    # raw order. Obtain the oracle's order from the actual leaf chain.
    with path.open("rb") as fd:
        fd.seek(1024)
        sb=fd.read(512)
        u=lambda b,i:int.from_bytes(b[i:i+2],"big")
        u32=lambda b,i:int.from_bytes(b[i:i+4],"big")
        assert sb[:2]==b"BD" and not any(sb[154:162])
        fd.seek(512*u(sb,28)+u32(sb,20)*u(sb,150))
        cat=fd.read(u32(sb,146))
        assert len(cat)==u32(sb,20)*u(sb,152) and u(cat,32)==512
    seen=set()
    raw={}
    leaf=u32(cat,24)
    prev=0
    while leaf:
        assert leaf not in seen
        seen.add(leaf)
        page=cat[512*leaf:512*(leaf+1)]
        assert len(page)==512 and page[8:10]==bytes([255,1]) and u32(page,4)==prev
        for i in range(u(page,10)):
            idx=u(page,510-2*i)
            key=page[idx:]
            assert 14<=idx<=505 and key[6]<=31
            if key[6]:
                raw.setdefault(u32(key,2),[]).append(key[7:7+key[6]])
        prev,leaf=leaf,u32(page,0)
    assert prev==u32(cat,28)
    assert sorted(raw[16])==sorted(keys) and sorted(raw[17])==sorted(listing)
    ranks={k[1]:i for i,k in enumerate(raw[16])}
    weights=[65537]*256
    for code,first in owner.items():
        weights[code]=ranks[first]
    listing=raw[17]
    print("ORDER Classic HFS:",len(owner),"probe bytes",len(keys),"classes",len(listing),"compound names",flush=True)
    return dict(weights=weights,raw=[x.hex() for x in listing],
                display=[x.decode("mac_roman") for x in listing],
                all=bytes(range(256)).decode("mac_roman"))


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise RuntimeError("only in an unprivileged designated lab")
    with TemporaryDirectory() as tmp:
        root=Path(tmp).resolve()
        reference=exercise(root)
        manifest=root/"order.json"
        manifest.write_text(json.dumps(reference))
        cmd=["go","test","-count=1","-v","-run","^TestClassic$","./examples/order"]
        out=subprocess.run(cmd,stdout=subprocess.PIPE,text=True,timeout=90,
                           env=dict(os.environ,DRE_ORDER_CASE=str(manifest)))
        print(out.stdout)
        out.check_returncode()
        assert "--- PASS: TestClassic " in out.stdout

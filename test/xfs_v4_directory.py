"""XF07t. Separate corroborated V4 block names and retired slot hints."""
import hashlib
import os
from pathlib import Path
import re
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from ext4 import kernel_image, tool
from indexed import deny
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsbackup import field
from xfsdevices import listing, require_lab, seal_xlog, trial, write_at

TAG = "XF07t"
MODE = ("--method","v4-owners")
ALL = (*MODE,"--include-live")
GONE = {6,7,8,14}


class Catalog:
    def __init__(self,kind):
        self.name="xfs-groups-v4-block-"+kind
        mapping={}
        x=self.raw=kernel_image(self.name,mapping)
        self.root,self.parent=mapping["roots"]
        self.ids={i:mapping["entry-%02d"%i][0] for i in range(18)}
        assert len(set(self.ids.values()))==18
        self.names={i:"capture-%02d-full.dat"%i for i in self.ids}
        self.body={i:hashlib.shake_256(name.encode()).digest(2049+37*i) for i,name in self.names.items()}
        self.block=b=field(x,4)
        g=b*field(x,84)
        shift=x[123]+x[124]
        size=field(x,104,2)
        self.page=b<<x[192]

        def inode(n):
            return (n>>shift)*g+(n%(1<<shift))*size

        def physical(fsb):
            return (fsb>>x[124])*g+(fsb%(1<<x[124]))*b

        off=inode(self.parent)
        self.log=physical(field(x,48,8))
        assert x[off+5]==2 and field(x,off+76)==1 and field(x,off+56,8)==self.page==4096
        fsb=field(x,off+100,16)>>21&((1<<52)-1)
        self.at=physical(fsb)
        p=x[self.at:self.at+self.page]
        assert p[:4]==b"XD2B"
        self.gaps=[(field(p,4+j*4,2),field(p,6+j*4,2)) for j in range(3)]
        assert self.gaps[1:]==[(240,96),(496,32)]
        self.gen={i:field(x,inode(n)+92)-int(i in GONE) for i,n in self.ids.items()}

    def oracle(self,path):
        text=tool("xfs_db","-f","-r","-c",f"inode {self.parent}","-c","bmap -d","-c","ls",path).decode()
        assert "data offset 0 startblock " in text
        entries={int(parts[1]):(int(parts[0]),parts[-2]) for line in text.splitlines()
                 if (parts:=line.split()) and parts[-1]=="(good)"}
        want={n:(6+4*i,self.names[i]) for i,n in self.ids.items() if i not in GONE}
        assert entries=={self.root:(4,".."),self.parent:(2,"."),**want},(entries,want)

    def check(self,r,subset=None):
        if subset is None:
            subset=set(self.ids)
        assert r["summary"]["status"]=="partial"
        rows={int(c["file"]["key"]["object"]):c["file"] for c in r["candidates"] or []}
        assert len(rows)==len(subset)==len(r["candidates"] or [])
        for i in subset:
            f=rows[self.ids[i]]
            live=i not in GONE
            assert f["status"]==("live" if live else "deleted")
            assert int(f["key"]["generation"])==self.gen[i]
            assert f["size"]==len(self.body[i])
            l,=f["links"]
            assert l["path"]=="catalog/"+self.names[i] and int(l["parent"])==self.parent
            assert l["proven"]==live and l["visibility"]==("visible" if live else "deleted")
            pos=48+i*32
            if live:
                assert f"current entry at byte {pos} " in l["reason"]
            else:
                assert f"logged slot [{pos},{pos+32})" in l["reason"]
                span="[496,528)" if i==14 else "[240,336)"
                assert "inside later unused range "+span in l["reason"]
                h=0
                for v in self.names[i].encode():
                    h=((h<<7)&0xffffffff)^(h>>25)^v
                assert f"unique stale hash {h:08x}," in l["reason"]
                assert l["reason"].endswith(f"inode generation {self.gen[i]}, historical hint only")
                stamps=re.findall(r" at ([0-9a-f]{16})",l["reason"])
                assert len(stamps)==2 and stamps[0]<stamps[1] and f["key"]["snapshot"]=="xlog-"+stamps[1]

    def receipts(self,r,files):
        self.check(r)
        candidates={c["id"]:c for c in r["candidates"]}
        seen={}
        for rc,body in zip(r["receipts"],files,strict=True):
            c=candidates[rc["candidate_id"]]
            f=c["file"]
            n=int(f["key"]["object"])
            assert n not in seen and digest(body)==rc["sha256"]
            assert any(e["check"]=="XFS V4" and e["result"]=="corroborated" for e in c["evidence"])
            assert not any(e["check"]=="metadata CRC32C" for e in c["evidence"])
            seen[n]=body
            off=0
            for run in f["runs"]:
                pos,size=run["physical"],run["length"]
                assert run["offset"]==off and run["state"]=="data"
                assert self.raw[pos:pos+size]==body[off:off+size]
                off+=size
            assert off==len(body)
        assert seen=={n:self.body[i] for i,n in self.ids.items()}

    def unnamed(self,r):
        files=[c["file"] for c in r.get("candidates") or []]
        assert len(files)==len(GONE) and {int(f["key"]["object"]) for f in files}=={self.ids[i] for i in GONE}
        assert all(not f.get("links") and f["status"]=="deleted" for f in files)


def controls(exe,s,root,path,doc):
    p=s.at
    x=s.raw
    member=doc["members"][0]

    def changed(*patches,gaps=()):
        member["gaps"]=[dict(offset=at,length=n) for at,n in gaps]
        try:
            for at,data in patches:
                write_at(path,at,data)
            return listing(exe,root,doc,*ALL)
        finally:
            for at,data in patches:
                write_at(path,at,x[at:at+len(data)])
            member.pop("gaps")

    # Remove every residual byte in each free run. Inject convincing
    # replacements in the same slots. Neither changes a historical label.
    for v in (0,0x61):
        edits=[(p+start+4,bytes([v])*(length-6)) for start,length in s.gaps]
        s.check(changed(*edits))
    s.check(changed(*[(p+48+i*32+9,b"outside-00-copy.dat") for i in sorted(GONE)]))
    locations=(0,4,8,12,23,25,31,39,42,47,55,56,57,76,79,240,243,335,496,527,624,627,
               s.page-16,s.page-12,s.page-8,s.page-1)
    for i in locations:
        s.unnamed(changed((p+i,bytes([x[p+i]^1]))))
    s.unnamed(changed(gaps=[(p+57,1)]))
    assert not changed(gaps=[(s.log+521,1)]).get("candidates")
    print(TAG,"conflicts",len(locations),3,1,1,flush=True)

    # A valid record checksum alone is insufficient. Change a logged
    # preimage while preserving the current directory and inode history.
    at=s.log+max(1024,field(x,102,2))
    while field(x,at)==0xfeedbabe and field(x,at+12)>0:
        end=at+512+field(x,at+12)
        record=x[at:end]
        old=record.find(s.names[7].encode())
        if old>=9:
            break
        at=end
    else:
        raise AssertionError("missing preimage")
    assert field(record,old-9,8)==s.ids[7]
    assert (old-9)%512>=4 and old%512>=4
    def edited(pos,body,unproven):
        data=bytearray(record)
        data[pos:pos+len(body)]=body
        seal_xlog(record)(data)
        r=changed((at,data))
        files={int(c["file"]["key"]["object"]):c["file"] for c in r["candidates"]}
        assert len(files)==18
        for i,k in s.ids.items():
            links=files[k].get("links") or []
            if i in unproven:
                assert not links,(i,links)
            else:
                assert len(links)==1 and links[0]["path"]=="catalog/"+s.names[i]
                assert links[0]["proven"]==(i not in GONE)

    edited(old,b"!",GONE)
    edited(old-9,s.ids[8].to_bytes(8,"big"),{7,8})
    print(TAG,"history",2,4,2,flush=True)

    a=root/"selectors"
    a.mkdir()
    j=Job(exe,a,"xfs",x)
    preview,_=j.run(*ALL,"--save-index","--list-only")
    s.check(preview)
    idx=("--from-index",preview["summary"]["index_id"])
    deny(j,"--method","v4-primary","--include-live",*idx)
    deny(j,*MODE,*idx)
    _,out=j.run(*ALL,*idx,"--directory","catalog")
    assert sorted(out)==sorted(b for i,b in s.body.items() if i not in GONE)
    _,out=j.run(*MODE,"--directory","catalog")
    assert not out
    d,_=j.run(*MODE,"--list-only")
    s.check(d,GONE)
    key=str(s.ids[7])
    target=next(c for c in d["candidates"] if c["file"]["key"]["object"]==key)
    offset=target["file"]["runs"][0]["physical"]
    _,out=j.run(*ALL,*idx,"--object",key)
    assert out==[s.body[7]]
    args=(*MODE,"--object",key,"--gap",f"{offset+711}:317")
    assert not j.run(*args)[1]
    r,out=j.run(*args,"--allow-partial","--join-fragments")
    assert out==[s.body[7][:711],s.body[7][1028:]]
    assert [q["logical"]["offset"] for q in r["receipts"]]==[0,1028]
    assert [c["grade"] for c in r["candidates"]]==["partial"]
    assert (a/"source").read_bytes()==x
    print(TAG,"selection",14,0,4,1,2,317,flush=True)


def restart(exe,worker,s,root):
    lead=513
    data=bytes(lead)+s.raw+bytes(-(lead+len(s.raw))%(4<<20))
    doc=striped(root,data,1<<20,4)
    args=("--driver","xfs",*ALL,"--read",f"{lead}:{len(s.raw)}")
    prior=None
    for stage in ("","probe","filesystem-batch"):
        j=Restart(exe,worker,root/(stage or "direct"),doc,args)
        p=j.plan()
        if stage:
            j.stop(p,stage)
            j.call("resume",p)
        else:
            j.call("run",p)
        r=j.report(p)
        s.check(r)
        assert sorted(j.files(p,r))==sorted(s.body.values())
        if prior is not None:
            compare(r,prior)
        j.call("resume",p)
        compare(j.report(p),r)
        prior=r
    print(TAG,"restart",4,lead,2,18,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    before=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None
    for kind in ("mid","large","small"):
        s=Catalog(kind)
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            path=root/"input"
            path.write_bytes(s.raw)
            path.chmod(0o400)
            s.oracle(path)
            doc=dict(members=[dict(id="data",path=str(path))],views=[],target="data")
            if before:
                s.unnamed(listing(before,root,doc,*ALL))
                print("block previous unnamed",kind,4,flush=True)
            s.unnamed(listing(exe,root,doc,"--method","v4-primary","--include-live"))
            r,bodies=trial(exe,root,doc,*ALL)
            s.receipts(r,bodies)
            print(TAG,"checked",s.name,len(bodies),sum(map(len,bodies)),14,4,flush=True)
            if kind=="mid":
                controls(exe,s,root,path,doc)
                if os.getenv("DRE_RESTART_TEST"):
                    restart(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),s,root)
            assert path.read_bytes()==s.raw
        del s

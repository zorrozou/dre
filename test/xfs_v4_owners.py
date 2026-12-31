"""IX02f. Check live ownership independently with xfs_db and generated originals."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from allocation import as_blocks
from ext4 import tool
from indexed import deny
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from trace_reads import complete_copy
from xfs_v4_space import query, reference
from xfsbackup import field
from xfsdevices import listing, require_lab, trial, write_at
from xfsv4 import Classic

TAG = "IX02f"
MODE = ("--method","v4-owners")
LIST = (*MODE, "--include-live")
ASK = ("--driver","xfs",*MODE)


def location(text, step):
    assert text.startswith("(") and text.endswith(")")
    i, k = map(int,text[1:-1].split("/"))
    return i*step+k


def oracle(path, s):
    # blockuse calls both a file's contents and its BMAP pages "data".
    # Subtract bmap's extents to identify the latter independently.
    x, b = s.raw, s.block
    step = s.stride//b
    count = len(x)//b
    args = ["-c","blockget -s"]
    for i in range(s.groups):
        args.extend(["-c",f"fsblock {i<<x[124]}","-c",f"blockuse -c {min(step,count-i*step)}"])
    output = tool("xfs_db","-f","-r",*args,path)
    blocks = {}
    inodes, owners, assigned, trees = set(), {}, set(), set()
    expected = ["reserved"]*count
    fixed = {"sb","agf","agi","agfl","btbno","btcnt","btino","freelist","log"}
    for k,line in enumerate(output.splitlines()):
        row = line.decode().split()
        assert row[0]=="block" and row[3]=="type" and location(row[2],step)==k
        kind = row[4]
        if kind=="free2":
            expected[k]="free"
        elif kind=="inode":
            inodes.add(k)
        elif kind in ("data","dir"):
            assert row[5]=="inode",row
            ino = int(row[6])
            assert owners.setdefault(ino,kind)==kind
            blocks.setdefault(ino,set()).add(k)
        else:
            assert kind in fixed,row
    assert k+1==count
    for ino, positions in blocks.items():
        args = ["-c",f"inode {ino}","-c","bmap -d"]
        lines = tool("xfs_db","-f","-r",*args,path).decode().splitlines()
        data = set()
        for line in lines:
            row=line.split()
            assert row[:2]==["data","offset"] and row[6]=="count"
            start=location(row[5],step)
            length=int(row[7])
            for j in range(start,start+length):
                assert j in positions and j not in assigned
                assigned.add(j)
                data.add(j)
                if owners[ino]=="data":
                    expected[j]="used"
        for j in positions-data:
            assert x[j*b:j*b+4]==b"BMAP"
            trees.add(j)
    paired, reserved, windows = reference(path,s)
    assert all((m=="free")==(n=="free") for m,n in zip(expected,paired,strict=True))
    assert all(expected[k]=="reserved" for k in reserved)
    for k in inodes|trees:
        windows.append((k*b,(k+1)*b))
    merged = []
    for lo,hi in sorted(windows):
        if merged and lo==merged[-1][1]:
            merged[-1]=(merged[-1][0],hi)
        else:
            assert not merged or merged[-1][1]<lo
            merged.append((lo,hi))
    return expected,merged,trees,blocks


def inspect(exe,path,size,**kwargs):
    return query(exe,path,0,size,flags=ASK,limit=3<<20,**kwargs)


def positive(exe,path,s,root,doc):
    x, b = s.raw,s.block
    want,windows,trees,blocks=oracle(path,s)
    report=complete_copy(lambda: inspect(exe,path,len(x),windows=windows))
    assert report["status"]=="completed"
    got=[]
    for row in report["segments"]:
        assert not row["offset"]%b and not row["length"]%b and not row.get("unconfirmed")
        got.extend([row["allocation"]]*(row["length"]//b))
        ref,=row["references"]
        proof=report["evidence"][ref]
        assert proof["confirmed"] and f"checked all {s.groups} AGs" in proof["source"]
        assert f"including {len(trees)} BMAP pages" in proof["source"]
    assert got==want
    assert all(got[k]=="reserved" for k in trees)
    # An independent payload gap cannot change the ownership census.
    pos=next(at for _,kind,_,at in s.want.values() if kind=="live")
    assert report==inspect(exe,path,len(x),extra=("--gap",f"{pos+9}:1"))
    r,bodies=trial(exe,root,doc,*LIST)
    s.folder_index={p:(len(data)-4221)//3 for p,n,data,_ in s.want.values() if n=="live"}
    s.verify_result(r,bodies,s.raw,set(s.want),False)
    for o in r["candidates"]:
        ev,=[e for e in o["evidence"] if e["check"]=="XFS V4 ownership"]
        assert ev["result"]=="corroborated" and f"checked all {s.groups} AGs" in ev["reason"]
    print(TAG,"balanced",s.name,len(got),len(bodies),sum(map(len,bodies)),flush=True)
    print("owner details",s.name,len(trees),got.count("reserved"),got.count("used"),got.count("free"),flush=True)
    return report,trees,blocks



def controls(exe,path,s,root,doc,baseline,trees,blocks):
    x,b,step = s.raw,s.block,s.stride
    isize = field(x,104,2)
    def inode(n):
        return (n>>s.shift)*step+(n%(1<<s.shift))*isize
    lives=sorted(i for i in s.want if s.want[i][1]=="live")
    n=next(i for i in lives if not i>>s.shift)
    m=next(i for i in lives if i>>s.shift)
    at,other=inode(n),inode(m)
    dead=inode(next(i for i in s.want if s.want[i][1]=="prior"))
    assert field(x,at+76)==field(x,other+76)==1
    assert field(x,at+64,8)==field(x,other+64,8)==2
    owner,=[k for k in blocks if len(blocks[k])>100]
    base=inode(owner)
    assert x[base+5]==3 and field(x,base+100,2)==1
    ptr=base+104+((x[base+82]*8 if x[base+82] else isize-100)-4)//16*8
    fsb=field(x,ptr,8)
    first=((fsb>>x[124])*(step//b)+fsb%(1<<x[124]))*b
    assert first//b in trees and len(trees)>1
    def flip(k):
        return k,bytes([x[k]^1])
    def moved(blockno):
        group,local=divmod(blockno,step//b)
        addr=(group<<x[124])+local
        return at+108,((addr<<21)+2).to_bytes(8,"big")
    data=next(item["offset"]//b for item in baseline["segments"]
              if item["allocation"]=="free" and item["length"]>=2*b)
    # The total block and inode counts are unchanged in this collision.
    tests=[
        (at+100,x[other+100:other+116]),moved(data),moved(1),moved(first//b),
        flip(135),flip(143),flip(151),flip(2*s.sector+40),flip(at+71),flip(at+80),
        (at+82,b"\xff"),(at+16,bytes(4)),flip(dead+3),flip(dead+96),
        flip(base+71),flip(base+79),flip(base+105),flip(base+101),
        (ptr+8,x[ptr:ptr+8]),(ptr,bytes(8)),flip(first),flip(first+5),flip(first+7),
        flip(first+15),flip(first+23),flip(first+31),flip(first+39),
    ]
    def withheld(extra=()):
        a=inspect(exe,path,len(x),extra=extra)
        assert a["status"]=="partial" and a["unknown_bytes"]==len(x) and not a["free_bytes"],a["status"]
        ev,=a["evidence"]
        assert not ev["confirmed"] and "ownership incomplete" in ev["source"]
        other_input=dict(members=[dict(id="data",path=str(path))],views=[],target="data")
        if extra:
            other_input["members"][0]["gaps"]=[dict(offset=int(extra[1].split(":")[0]),length=1)]
        r=listing(exe,root,other_input,*LIST)
        assert not r.get("candidates") and any(e["check"]=="XFS V4 ownership"
              for e in r["filesystems"][0].get("issues",[]))
        return ev["source"]
    for j,(pos,body) in enumerate(tests):
        assert body and x[pos:pos+len(body)]!=body,j
        try:
            write_at(path,pos,body)
            reason=withheld()
            if j==0:
                assert "overlapping" in reason,reason
                # The local paired maps alone cannot detect this fault.
                assert query(exe,path,0,len(x))["status"]=="completed"
                assert len(listing(exe,root,doc,"--method","v4-primary","--include-live")["candidates"])>0
        except Exception:
            print("mutation",j,pos,len(body),flush=True)
            raise
        finally:
            write_at(path,pos,x[pos:pos+len(body)])
    missing=[at+90,dead+4,first+23,other+102,step+field(x,step+s.sector+16)*b+8]
    for pos in missing:
        extra=("--gap",f"{pos}:1")
        withheld(extra)
        # The caller may ask about one block in a completely different AG.
        lo=step*2 if pos<step else 0
        assert query(exe,path,lo,17,flags=ASK,extra=extra)["unknown_bytes"]==17
    assert inspect(exe,path,len(x))==baseline and path.read_bytes()==x
    job=Job(exe,root,"xfs",s.raw)
    r,files=job.run(*LIST,"--save-index")
    assert sorted(files)==s.outputs(s.want)
    idx=r["summary"]["index_id"]
    deny(job,"--method","v4-primary","--include-live","--from-index",idx)
    _,files=job.run(*LIST,"--from-index",idx,"--directory","set-00")
    assert files==[raw for p,k,raw,_ in s.want.values() if k=="live" and s.folder_index[p]==0]
    print(TAG,"mutations",len(tests),len(missing),1,flush=True)



def restart(exe,worker,s,root,baseline):
    lead=513
    data=bytes(lead)+s.raw+bytes(-(lead+len(s.raw))%(4<<20))
    doc=striped(root,data,1<<20,4)
    args=(*ASK,"--read",f"{lead}:{len(s.raw)}")
    for stage in ("created","done"):
        j=Restart(exe,worker,root/stage,doc,(*args,"--inspect-allocation",f"0:{len(s.raw)}"))
        p=j.plan()
        j.stop(p,stage)
        for _ in range(2):
            j.call("resume",p)
            a=j.report(p)["allocation"]
            for k in ("segments","evidence","status","free_bytes","unknown_bytes"):
                assert a[k]==baseline[k]
            assert not list(j.out.iterdir())
    prior=None
    for stage in ("","probe","filesystem-batch"):
        j=Restart(exe,worker,root/(stage or "direct"),doc,(*args,"--include-live"))
        p=j.plan()
        if stage:
            j.stop(p,stage)
            j.call("resume",p)
        else:
            j.call("run",p)
        r=j.report(p)
        assert sorted(j.files(p,r))==s.outputs(s.want)
        if prior is not None:
            compare(r,prior)
        j.call("resume",p)
        compare(j.report(p),r)
        prior=r
    print(TAG,"restart",4,lead,2,2,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    prev=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None
    for kind in ("mid","large","small"):
        s=Classic("xfs-groups-v4-tree-"+kind)
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            path=root/"input"
            path.write_bytes(s.raw)
            path.chmod(0o400)
            doc=dict(members=[dict(id="data",path=str(path))],views=[],target="data")
            if prev:
                listing(prev,root,doc,*LIST,invalid=True)
                print("ownership previous denied",s.name,flush=True)
            a,trees,blocks=positive(exe,path,s,root,doc)
            if kind=="mid":
                controls(exe,path,s,root,doc,a,trees,blocks)
                if os.getenv("DRE_RESTART_TEST"):
                    restart(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),s,root,a)
            assert path.read_bytes()==s.raw
        del s

"""NT03a. Six unmounted states of one synthetic Linux-created NTFS volume."""
from hashlib import sha256,shake_256
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from ext4 import kernel_image
from ntfs import layout
from restart import snapshot
from versions import submit,versions

PATH="project/report"
LIVE=("--driver","ntfs","--include-live")
WIDTH=64<<20


def body(n):
    return shake_256(("NT03-history-"+str(n)).encode()).digest(8*4096+77 if n==2 else 32*4096+11)


def captures():
    ids={}
    all_bytes=kernel_image("ntfs-history",ids)
    assert len(all_bytes)==6*WIDTH
    first=ids["0"]
    assert first["project/alias"]==first[PATH]
    assert ids["2"]["project/second"]==ids["2"][PATH]!=first[PATH]
    assert ids["2"]["project"]==first["project"]!=ids["3"]["project"]
    assert ids["3"]["project"]==ids["4"]["project"]==ids["2"][PATH]
    assert ids["3"][PATH]==ids["4"][PATH] and first[PATH]!=ids["3"][PATH]
    assert {s["remain"] for s in ids.values()}=={first["remain"]}
    return ids,all_bytes


def view(data,i):
    return data[i*WIDTH:(i+1)*WIDTH]


def stream(j,p,r):
    out=j.target/("job-"+p["id"])
    expected=set()
    bits={}
    for t in r["receipts"] or []:
        path=out/t["file"]
        assert t["verified"] and path not in expected and not path.is_symlink()
        expected.add(path)
        data=path.read_bytes()
        assert sha256(data).hexdigest()==t["sha256"] and len(data)==t["logical"]["length"]
        bits.setdefault(t["candidate_id"],[]).append((t["logical"]["offset"],data))
    assert expected==set(out.iterdir() if out.exists() else [])
    result={}
    for x in r["candidates"] or []:
        o=x["file"]
        k=o["key"]
        key=int(k["object"])
        assert x["driver"]=="ntfs" and key not in result and not k.get("stream")
        result[key]=(x,sorted(bits.pop(x["id"],[])))
    assert not bits
    return result


def check_shared(exe,work,jobs,old,recent,checked):
    from queryreports import audit as audit_query
    from acceptance import cli
    for index,pin in enumerate(jobs):
        ref=["--work",work,"--job",pin.split("@")[0]]
        stats,events=audit_query(exe,ref,page=2)
        shared=[v["candidate_id"] for v in events if v.get("ntfs_shared_mapping")]
        assert len(shared)==stats.get("ntfs_overlap_candidates",0)==(2 if index==5 else 0)
        assert not stats.get("ntfs_overlap_incomplete")
        page=cli(exe,"query",*ref,"--tree","--unplaced","--limit",32)
        assert not page.get("ntfs_overlap_incomplete")
        assert set(shared)=={v["candidate_id"] for v in page.get("targets",[]) if v.get("ntfs_shared_mapping")}
        if index!=5:continue
        found=cli(exe,"query",*ref,"--receipt-sha256",sha256(body(4)).hexdigest(),"--snapshot",stats["snapshot"])
        assert not found["checked_now"] and not found.get("ntfs_overlap_incomplete")
        assert {v["candidate_id"] for v in found["rows"] if v.get("ntfs_shared_mapping")}==set(shared)
        assert sum(v["whole"] for v in found["rows"] if v.get("ntfs_shared_mapping"))==2
        print("RU03g shared",len(shared),flush=True)
        for key in (old,recent):
            result=versions(exe,work,[pin],[],"--object",key)
            assert result["rows"]==result["whole"]==result["ntfs_overlap_candidates"]==1
            assert result["sources"][0]["ntfs_overlap_candidates"]==1
            row,=result["items"]
            assert row["ntfs_shared_mapping"] and row["candidate_id"] in shared
            assert all(x==row["candidate_id"] or x not in str(result) for x in shared)
            assert row["sha256"]==sha256(body(4)).hexdigest()
    by=versions(exe,work,jobs,[],"--object",old,"--summary")
    assert by["ntfs_overlap_candidates"]==1 and not by.get("ntfs_overlap_incomplete")
    rows=versions(exe,work,jobs,[],"--object",old,"--offset",0,"--limit",1)
    assert rows["ntfs_overlap_candidates"]==1 and not rows["items"][0].get("ntfs_shared_mapping")
    assert versions(exe,work,jobs,[],"--object",old,"--offset",5)["items"][0]["ntfs_shared_mapping"]
    # A plan that selects one candidate retains the preselection warning,
    # including when the original digest prevents delivery.
    focused=versions(exe,work,[checked[-1]],[],"--object",old)
    assert focused["by_original"]=={"different":1} and focused["ntfs_overlap_candidates"]==1
    assert focused["items"][0]["ntfs_shared_mapping"]
    assert not focused["whole"] and not focused.get("ntfs_overlap_incomplete")
    print("NT03b overlap 2 deleted records, 1 per object, 5 other views separate",flush=True)


def audit(exe,root):
    slots,raw=captures()
    work=root/"jobs"
    work.mkdir()
    initial=slots["0"]
    old=initial[PATH]
    small=initial["project/small"]
    empty=initial["project/empty"]
    stable=initial["remain"]
    recent=slots["4"][PATH]
    inputs=[view(raw,i) for i in range(6)]
    del raw
    disk,cluster,record=layout(inputs[0])
    assert cluster==4096
    off=inputs[0].index(body(0))
    assert off%cluster==0
    skip=9*cluster
    assert inputs[1][off:off+len(body(0))]==body(0)
    assert inputs[2][off+skip:off+len(body(0))]==body(0)[skip:]
    for i in (0,2,3,4,5):
        actual=body(min(i,4))
        assert inputs[i].count(actual)==1 and inputs[i].index(actual)==off
    def save(i,data,*flags):
        j,p,r,d=submit(exe,root,work,i,data,flags)
        objs=stream(j,p,r)
        pin=p["id"]+"@"+d["snapshot"]
        j.src.unlink()
        if j.target.exists():j.target.rename(j.root/"records-offline")
        return pin,objs
    jobs=[]
    live={}
    for i,data in enumerate(inputs):
        pin,objects=save(i,data,*LIVE,"--allow-partial")
        jobs.append(pin)
        expect={stable:[(0,b"stable")],empty:[(0,b"")],small:[(0,b"abc")]}
        expect[old]=[[(0,body(0))],[(0,body(0))],[(skip,body(0)[skip:])],[],[],[(0,body(4))]][i]
        if i in (2,3,4):expect[slots[str(i)][PATH]]=[(0,body(i))]
        if i>=3:expect[slots[str(i)]["project/small"]]=[(0,b"xyz" if i==3 else b"xyz2")]
        if i==5:expect[recent]=[(0,body(4))]
        assert set(objects)==set(expect)
        for k,want in expect.items():
            x,bits=objects[k]
            o=x["file"]
            assert bits==want,(i,k,[len(v) for off,v in bits])
            names={p for p,v in slots[str(i)].items() if v==k}
            assert (o["status"]=="live")==bool(names)
            proven={p["path"] for p in o.get("links",[]) if p.get("proven")}
            assert proven==names,(i,k,proven)
            if k==old and i:
                assert any(z["check"]=="historical ownership" and z["result"]=="unknown"
                           for z in o["evidence"])
            if k==old and i in (2,3,4):
                assert x["grade"]=="partial" and x["readable"]==(len(body(0))-skip if i==2 else 0)
                assert [(z["offset"],z["length"]) for z in x["content"] if z["state"]=="missing"]==[
                    (0,skip if i==2 else len(body(0)))]
        if i==0:original=objects[old][0]["id"]
        assert original==objects[old][0]["id"]
        if i in (3,4):live[i]=objects[recent][0]["file"]
    assert live[3]["key"]["generation"]!=live[4]["key"]["generation"]
    assert live[3]["links"][0]["parent"]!=live[4]["links"][0]["parent"]
    # The independently known parent is unreadable or has a stale sequence.
    parent=slots["4"]["project"]
    pos=disk+record*parent
    changed=bytearray(inputs[4])
    assert changed[pos:pos+4]==b"FILE"
    changed[pos+16]^=1
    for i,(data,flags) in enumerate(((inputs[4],("--gap",f"{pos}:{record}")),(bytes(changed),()))):
        k,v=save(6+2*i,data,*LIVE,*flags)
        assert v[recent][1]==[(0,body(4))] and v[stable][1]==[(0,b"stable")]
        a=versions(exe,work,[k],[],"--object",recent)
        assert a["unplaced"]==a["whole"]==1 and a["items"][0]["paths"]==[]
        assert not versions(exe,work,[k],[PATH])["rows"]
        k,v=save(7+2*i,data,*LIVE,"--directory","project",*flags)
        assert not any(y for x,y in v.values())
        assert not versions(exe,work,[k],[],"--object",recent)["rows"]
    # Releasing the replacement does not restore the original contents.
    checked=[]
    for i in (1,2,5):
        k,v=save(i+10,inputs[i],"--driver","ntfs","--candidate",original,"--match-sha256",sha256(body(0)).hexdigest())
        checked.append(k)
        assert v[old][1]==([(0,body(0))] if i==1 else [])
    saved=snapshot(work)
    check_shared(exe,work,jobs,old,recent,checked)
    def find(n,*opts,pins=jobs):
        return versions(exe,work,pins,[],"--object",n,*opts)
    current=versions(exe,work,jobs,[PATH])
    assert current["rows"]==current["contents"]==current["whole"]==4
    assert current["by_original"]=={"not_checked":4}
    assert [v["sha256"] for v in current["items"]]==[sha256(body(i)).hexdigest() for i in (0,2,3,4)]
    a=find(old)
    assert a["rows"]==6 and a["whole"]==3 and a["contents"]==2 and a["unplaced"]==5
    assert a["items"][-1]["sha256"]==sha256(body(4)).hexdigest()
    assert a["items"][-1]["original_sha256_result"]=="not_checked"
    assert find(recent,"--generation",live[3]["key"]["generation"])["rows"]==1
    assert find(recent,"--generation",live[4]["key"]["generation"])["rows"]==2
    c=find(old,pins=checked)
    assert [v["original_sha256_result"] for v in c["items"]]==["matched","unavailable","different"]
    assert c["by_original"]=={"matched":1,"unavailable":1,"different":1}
    assert c["by_original"]==find(old,"--summary",pins=checked)["by_original"]
    assert c["by_original"]==find(old,"--offset",2,pins=checked)["by_original"]
    assert c["whole"]==c["contents"]==1 and c["unplaced"]==3
    assert all(not set(v).intersection({"sha256","file","content_group"}) for v in c["items"][1:])
    assert snapshot(work)==saved
    print("NT03a history 6 views, 4 path matches, 2 generations, old deliveries",
          *[v["delivery"]["written"] for v in a["items"]],flush=True)
    print("NT03a original matched, unavailable, different. 2 parent faults withheld",flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1":
        raise SystemExit("Use the isolated lab")
    with TemporaryDirectory() as d:audit(Path(sys.argv[1]).resolve(),Path(d))

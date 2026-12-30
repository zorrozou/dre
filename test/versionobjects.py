"""SN02b. Group a key across detached views, without promoting name hints."""
from hashlib import sha256
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from restart import snapshot
from versionlvm import views
from versions import PATH,versions


def compare(exe,root):
    work,jobs,bodies=views(exe,root)
    ids=[k for k,r in jobs]
    for item in root.iterdir():
        if item!=work and item.is_dir():item.rename(item.with_suffix(".offline"))
    saved=snapshot(work)
    keys=[r["candidates"][0]["file"]["key"] for k,r in jobs]
    assert {k["object"] for k in keys}=={"14"} and {k["generation"] for k in keys}=={"0"}
    classic,thin=keys[0]["volume"],keys[2]["volume"]
    assert classic!=thin and [k["volume"] for k in keys]==[classic]*2+[thin]*4
    assert len({k["storage_version"] for k in keys})==6
    def lookup(*args,select=(),jobs=ids):
        a=versions(exe,work,jobs,select,"--object","14",*args)
        assert a.get("unplaced",0)==sum(s.get("unplaced",0) for s in a["sources"])
        return a
    from versions import compare_brief
    a=lookup()
    assert compare_brief(exe,work,ids,[],"--object","14")==a
    assert (a["rows"],a["whole"],a["contents"],a["snapshot_live"],a["unplaced"])==(6,5,4,3,2)
    assert [s.get("unplaced",0) for s in a["sources"]]==[0]*4+[1]*2
    rows=a["items"]
    for i,x in enumerate(rows):
        assert x["job_id"]==ids[i] and x["key"]==keys[i]
        assert x["candidate_id"]==jobs[i][1]["candidates"][0]["id"]
        assert x["paths"]==([PATH] if i<4 else [])
        assert x.get("name_unconfirmed",False)==(i>=4)
        assert x["status"]==("deleted" if i>=4 else "live")
        if i!=4:
            assert x["delivery"]["whole"] and x["sha256"]==sha256(bodies[i if i<4 else 2]).hexdigest()
        else:
            assert not x["delivery"]["whole"] and x["delivery"]["written"]==len(bodies[2])-65536
            assert not set(x).intersection({"file","sha256","content_group"})
    assert rows[5]["content_group"]==rows[2]["content_group"]
    assert not a["sources"][5].get("snapshot_live") and not a["sources"][4].get("snapshot_live")
    pins=[s["job_id"]+"@"+s["snapshot"] for s in a["sources"]]
    assert lookup("--generation","0","--driver","ext4","--stream=",jobs=pins)==a
    assert lookup("--summary")=={k:v for k,v in a.items() if k!="items"}
    assert lookup("--offset",4,"--limit",1)["next"]==5
    assert lookup("--offset",5)["items"]==rows[5:]
    assert lookup("--volume",thin)["rows"]==4
    assert lookup("--volume",classic)["items"]==rows[:2]
    assert lookup("--generation","00")["rows"]==0
    assert lookup("--volume",classic,"--status","deleted")["rows"]==0
    assert lookup("--driver","ntfs")["rows"]==0
    assert lookup("--stream","notes")["rows"]==0
    assert lookup(select=[PATH])==versions(exe,work,ids,[PATH])
    assert lookup("--status","deleted",select=[PATH])["rows"]==0
    d=lookup("--volume",thin,"--generation","0","--status","deleted")
    assert d["rows"]==d["unplaced"]==2 and d["whole"]==1 and not d.get("snapshot_live")
    assert PATH not in str(d) and "report" not in str(d["items"])
    rejected=0
    for flag in ("--object","--volume","--generation","--driver"):
        prefix=[] if flag=="--object" else ["--object","14"]
        for more in ((flag,""),(flag,"A",flag,"B"),(flag,"y"*1025)):
            versions(exe,work,ids,[PATH],*prefix,*more,fail=True)
            rejected+=1
    for flag in ("--volume","--generation"):
        for paths in ([PATH],[]):
            versions(exe,work,ids,paths,flag,"0",fail=True)
            rejected+=1
    assert snapshot(work)==saved
    print("SN02b lvm",a["rows"],a["whole"],a["contents"],a["unplaced"],a["snapshot_live"],
          "invalid",rejected,flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1":raise SystemExit("Use the isolated lab")
    with TemporaryDirectory() as d:compare(Path(sys.argv[1]).resolve(),Path(d))

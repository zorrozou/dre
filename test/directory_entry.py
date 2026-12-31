"""RU04j. Explain one observed name. Only the saved report is online."""
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from directory import make
from directory_hints import HISTORY, OPTIONS, TREE, job, output, pages, state
from directory_snapshot import INIT, PIN
from querytokens import offline
from restart import Job, snapshot
from storage import gpt_ext4_disk, striped
from xfs_v4_sparse import Sparse
from xfs_v4_untracked import EXTRA
from xfsdevices import require_lab

TAG="RU04j"
DETAIL="--directory-entry"


def read(exe,ref,prior=None):
    cmd=("query",*ref)
    whole=output(exe,*cmd)
    report=json.loads(whole)
    d=report["directories"]
    seal=cli(exe,*cmd,TREE,INIT,"--summary")["snapshot"]
    stats,rows,_=pages(exe,ref,PIN,seal,old=prior)
    assert stats["snapshot"]==seal
    owners={r["object"]:r for r in rows if r.get("page_refs")}
    names={i:r for r in rows for i in r.get("entry_refs",[])}
    assert len(names)==sum(len(r.get("entry_refs",[])) for r in rows)==len(d["entries"])
    def trace(i):
        raw=output(exe,*cmd,DETAIL,i,PIN,seal)
        item=json.loads(raw)
        assert item["job_id"]==ref[3] and item["snapshot"]==seal and item["diagnostic_only"] is True
        assert item["driver"]==d["driver"]["name"] and item["driver_version"]==d["driver"]["version"]
        assert item["status"]==report["summary"]["status"]
        entry=d["entries"][i]
        row=names[i]
        assert item["entry_ref"]==i and item["entry"]==entry
        assert item["display_path"]==row["display_path"] and item["observations"]==len(row["entry_refs"])
        page=d["pages"][entry["page"]]
        expected={k:page[k] for k in ("offset","length","owner","generation","kind","state","checksum","inode_record") if k in page}
        if "leaf" in page:
            expected.update(ordinal=page["leaf"]["ordinal"])
        if "journal" in page:
            expected.update({k:page["journal"][k] for k in ("sequence","release_sequence")})
        assert item["page"]==expected
        assert not set(item)&{"work","source","output","candidates","receipts","evidence_path","confirmed"}
        owner=page["owner"]
        parts=[entry["display"]]
        gapped=False
        for a in item["ancestors"]:
            parent=owners[owner]
            assert a["object"]==owner and a["name_source"]==parent["name_source"]
            assert a["page_count"]==len(parent["page_refs"]) and a["parent_page"] in parent["page_refs"]
            assert d["pages"][a["parent_page"]]["parent"]==a["parent"]==parent["parent"]
            if a["name_source"]=="root":
                assert a["label"]=="." and a["parent"]==owner and "name" not in a
                break
            if a["name_source"]=="observed":
                k=parent["entry_refs"][0]
                source=d["entries"][k]
                name={s:source[s] for s in ("page","offset","name_hex","evidence","target")}
                assert a["name"]==dict(name,entry_ref=k,observations=len(parent["entry_refs"]))
                assert a["label"]==source["display"]
                assert d["pages"][source["page"]]["owner"]==a["parent"]
            else:
                assert a["name_source"]=="generated" and "name" not in a
                gapped=True
            parts.append(a["label"])
            owner=a["parent"]
        else:
            raise AssertionError(item["stop"])
        assert item["ancestors"][-1]==a and item["stop"]=="root" and "stop_object" not in item
        assert "/".join(reversed(parts))==item["display_path"]
        assert item["chain"]==("gapped" if gapped else "rooted")
        return item,raw
    return trace,seal,d,whole


def invalid(exe,ref,seal,n,old):
    flags=((DETAIL,0),(DETAIL,0,PIN,"0"*64),(DETAIL,0,PIN,""),(DETAIL,0,INIT),
           *((DETAIL,v,PIN,seal) for v in ("",n,32767,32768,-1,"+1","01","0x0","1.0","1 ","0/1","1"*120)),
           *((DETAIL,0,PIN,seal,*v) for v in ((DETAIL,0),(TREE,),("--tree",),("--limit",1),("--offset",0),
             ("--summary=false",),("--jsonl",),("--hint-name","abc"),("--with-snapshot",),("--driver","ext4"))))
    for args in flags:
        output(exe,"query",*ref,*args,fail=True)
    if old:output(old,"query",*ref,DETAIL,0,PIN,seal,fail=True)
    print(TAG,"invalid",len(flags),flush=True)


def ext(exe,prior,size,large=False,counter=None):
    raw,truth=make(size,"parent-node-history" if large else "small")
    with job(prior or exe,raw,*OPTIONS,*([HISTORY] if large else [])) as ref:
        saved=state(ref)
        trace,seal,d,report=read(exe,ref,prior)
        if large:
            query=output(exe,"query",*ref,TREE,INIT,"--hint-folder-contains","oved-1","--hint-name-contains","ember.d")
            hit=json.loads(query)
            row,=hit["entries"]
            i,=row["entry_refs"]
            assert hit["snapshot"]==seal
            item,detail=trace(i)
            name=item["ancestors"][0]["name"]
            assert name["evidence"]=="journal" and item["chain"]=="rooted"
            assert row["display_path"].endswith("archive/removed-1/member.dat")
            owner,_=trace(name["entry_ref"])
            assert "sequence" in owner["page"] and "release" in owner["entry"]
            assert owner["entry"]["object"]==item["page"]["owner"]
            if counter:
                count,trial=counter
                compact=json.dumps(json.loads(report),separators=(",",":"),ensure_ascii=False).encode()+b"\n"
                print("trace tokens",trial,len(d["entries"]),*map(count,(query,report,compact,detail)),flush=True)
            else:
                print(TAG,"journal",size,len(d["entries"]),len(item["ancestors"]),len(owner["ancestors"]),flush=True)
        else:
            found=[trace(i)[0] for i in range(len(d["entries"]))]
            gaps=[x for x in found if x["chain"]=="gapped"]
            assert gaps and any(x["entry"]["name_hex"]=="ff2d6f6c64" for x in gaps)
            assert any(x["entry"]["name_hex"]=="旧文件.txt".encode().hex() for x in gaps)
            print(TAG,"small",size,len(found),len(gaps),flush=True)
            if size==1024:invalid(exe,ref,seal,len(found),prior)
        assert saved==state(ref)


def xfs(exe,prior):
    s=Sparse("sparse")
    for live in (True,False):
        with job(prior or exe,s.raw,*EXTRA,*(["--include-live"] if live else [])) as ref:
            saved=state(ref)
            trace,seal,d,_=read(exe,ref,prior)
            weak=[i for i,e in enumerate(d["entries"]) if e["target"]=="untracked"]
            assert len(weak)==217
            for i in weak[:2]+weak[-2:]:
                item,_=trace(i)
                assert item["entry"]["slot"]["untracked_record"]["length"]>0
                assert item["chain"]==("rooted" if live else "gapped")
            hits=cli(exe,"query",*ref,TREE,PIN,seal,"--hint-name-contains","invoice","--hint-state","deleted")
            assert hits["rows"]==4
            for row in hits["entries"]:
                item,_=trace(row["entry_refs"][0])
                assert item["chain"]==("rooted" if live else "gapped")
            assert state(ref)==saved
            print(TAG,"xfs",int(live),len(weak),hits["rows"],flush=True)


def layout(exe):
    disk,_=gpt_ext4_disk()
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        j=Job(exe,None,root,striped(root,disk,4096,2),[*OPTIONS,"--partition",1])
        p=j.plan()
        ref=("--work",j.work,"--job",p["id"])
        j.call("run",p)
        before=snapshot(j.work)
        trace,seal,d,_=read(exe,ref)
        one,_=trace(0)
        assert one["partition"]==1 and snapshot(j.work)==before
        j.call("resume",p)
        output(exe,"query",*ref,DETAIL,0,PIN,seal,fail=True)
        again,pin,_,_=read(exe,ref)
        assert again(0)[0]==dict(one,snapshot=pin) and not list(j.out.iterdir())
        print(TAG,"striped",len(d["entries"]),1,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    if sys.argv[2:]==["--tokens"]:
        import tiktoken
        import tiktoken.load
        tiktoken.load.read_file=offline
        assert tiktoken.__version__=="0.12.0"
        enc=tiktoken.get_encoding("o200k_base")
        for trial in range(1,4):
            ext(exe,None,1024,True,(lambda b:len(enc.encode_ordinary(b.decode())),trial))
    else:
        earlier=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
        for size in (1024,2048,4096):ext(exe,earlier,size)
        ext(exe,earlier,1024,True)
        layout(exe)
        xfs(exe,earlier)

"""RU04h. Offline substring search over diagnostic names, not path labels."""
import json
from pathlib import Path
import sys

from directory import make
from directory_hints import HISTORY, OPTIONS, TREE, job, output, pages, state
from querytokens import offline
from xfs_v4_sparse import Sparse
from xfs_v4_untracked import EXTRA
from xfsdevices import require_lab

TAG="RU04h"
FOLDER="--hint-folder-contains"
NAME="--hint-name-contains"


def inspect(exe,ref,prior=None):
    saved=state(ref)
    d=json.loads(output(exe,"query",*ref))["directories"]
    base,rows,whole=pages(exe,ref,limit=64,old=prior)
    owners={x["object"]:x for x in rows if x.get("page_refs")}
    def originals(row):
        return {bytes.fromhex(d["entries"][i]["name_hex"]) for i in row.get("entry_refs",[])}
    def lineage(row):
        found=set()
        if row.get("name_source")=="root":
            return found
        owner=row["parent"]
        while owner in owners:
            parent=owners[owner]
            if parent["name_source"]=="root":
                break
            if parent["name_source"]=="observed":
                found.update(originals(parent))
            owner=parent["parent"]
        return found
    def check(folder="",name="",extra=(),limit=64):
        opts=[*extra]
        if folder:
            opts.extend((FOLDER,folder))
        if name:
            opts.extend((NAME,name))
        expected=rows
        if extra:
            _,expected,_=pages(exe,ref,*extra,old=prior)
        if folder:
            expected=[r for r in expected if any(folder.encode() in x for x in lineage(r))]
        if name:
            expected=[r for r in expected if any(name.encode() in x for x in originals(r))]
        stats,part,replies=pages(exe,ref,*opts,limit=limit)
        assert part==expected and stats["source_rows"]==base["rows"]
        assert stats["observations"]==sum(len(r.get("entry_refs",[])) for r in part)
        assert stats==json.loads(output(exe,"query",*ref,TREE,*opts,"--summary"))
        return part,replies
    return saved,rows,whole,check


def ext(exe,prior,size,large=False,counter=None):
    data,truth=make(size,"parent-node-history" if large else "small")
    lookup={n:k for k,p,n in truth}
    with job(exe,data,*OPTIONS,*([HISTORY] if large else [])) as ref:
        saved,rows,whole,check=inspect(exe,ref,prior)
        if large:
            opts=("--hint-name","member.dat")
            baseline=pages(exe,ref,*opts,limit=64,old=prior)
            assert len(baseline[1])==3
            one,replies=check("oved-1","ember.d")
            assert len(one)==1 and one[0]["parent"]==lookup[b"removed-1"]
            assert one==check("oved-1",extra=opts)[0]
            assert len(check("rchiv","moved-",("--hint-evidence","journal"),1)[0])==3
            assert len(check("moved-","ember",limit=1)[0])==3
            assert not check("rchiv","KEY-00")[0]
            assert not check("archive","archive")[0]
            assert len(check("arch","key-0000",limit=3)[0])==10
            by_number=pages(exe,ref,*opts,"--hint-parent",one[0]["parent"],limit=64,old=prior)
            assert one==by_number[1]
            if counter:
                count,trial=counter
                costs=[sum(count(q) for q in batch) for batch in (whole,baseline[2],replies,by_number[2])]
                print("diagnostic tokens",trial,len(rows),len(whole),*costs)
            else:
                print(TAG,"history",size,len(rows),len(baseline[1]),len(one),len(whole))
        else:
            hit,_=check("est","文件",("--hint-chain","gapped"))
            assert len(hit)==1 and hit[0]["object"]==lookup["旧文件.txt".encode()]
            assert check("kep","旧文")[0]==hit
            assert not check("former","旧文")[0]
            assert not check("directory-","文件")[0]
            bad,_=check("est","-ol",("--hint-under",lookup[b"former"]))
            assert len(bad)==1 and bad[0]["object"]==lookup[b"\xff-old"]
            assert not check("est","�")[0]
            assert check("est",extra=("--hint-name-hex","ff2d6f6c64"))[0]==bad
            assert not check("keP","文件")[0]
            assert len(check("kep",".txt",limit=2)[0])==3
            print(TAG,"small",size,len(rows),len(hit),len(bad))
            if size==1024:
                cmd=("query",*ref,TREE)
                wrong=[(opt,s) for opt in (NAME,FOLDER) for s in ("","a/b","a\\b","x:y","名"*86,"a\nb")]
                wrong.extend([(NAME,"a",NAME,"b"),(FOLDER,"a",FOLDER,"b"),
                              (NAME,"a","--hint-name","a"),(NAME,"a","--hint-name-hex","61")])
                for args in wrong:
                    output(exe,*cmd,*args,fail=True)
                output(exe,"query",*ref,NAME,"abc",fail=True)
                output(exe,"query",*ref,FOLDER,"abc",fail=True)
                print(TAG,"invalid",len(wrong)+2)
        assert state(ref)==saved


def xfs(exe,prior):
    s=Sparse("sparse")
    for live in (True,False):
        with job(exe,s.raw,*EXTRA,*(["--include-live"] if live else [])) as ref:
            saved,rows,_,check=inspect(exe,ref,prior)
            known=check("ort","voice-0",("--hint-state","deleted"))[0]
            assert len(known)==(2 if live else 0)
            assert all(x["parent"]==str(s.children[0]) for x in known)
            assert len(check("atal","invoice",("--hint-chain","rooted"))[0])==(48 if live else 0)
            assert len(check("atal","invoice",("--hint-chain","rooted","--hint-state","deleted"))[0])==(4 if live else 0)
            extra,_=check("atal","live-",("--hint-state","untracked"))
            assert len(extra)==(217 if live else 0)
            assert len(check(name="live-",extra=("--hint-state","untracked"))[0])==217
            assert not check("north","live-")[0]
            assert state(ref)==saved
            print(TAG,"xfs",int(live),len(rows),len(known),len(extra),flush=True)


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
        for size in (1024,2048,4096):
            ext(exe,earlier,size)
        ext(exe,earlier,1024,True)
        xfs(exe,earlier)

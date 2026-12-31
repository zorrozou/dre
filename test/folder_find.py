"""RU04e. Find a file by a fragment of an ancestor's name, offline."""
from hashlib import shake_256
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from ext4 import tool
from preview import Pair
from queryreports import output
from querytokens import offline
from restart import snapshot
from versions import prepare, submit, versions, compare_brief, EXT
from xfsdevices import require_lab

TAG = "RU04e"
SEARCH = ("--folder-contains","north","--ignore-case","--name","report.csv")


def aliases(exe,prior,root):
    _,_,raw,old,_ = prepare(root)
    work = root/"work"
    work.mkdir()
    pins = []
    for i,flags in enumerate((EXT,EXT+("--directory","docs"),EXT+("--list-only",),EXT+("--report-only",))):
        j,p,r,d = submit(exe,root,work,i,raw,flags)
        pins.append(p["id"]+"@"+d["snapshot"])
        j.src.rename(j.root/"offline")
        if j.target.exists():
            j.target.rename(j.root/"absent")
    before = snapshot(work)
    scoped = ("--folder-contains","cs2","--name","REPORT","--ignore-case")
    found = compare_brief(exe,work,pins,[],*scoped)
    exact = versions(exe,work,pins,["docs2/report"])
    assert found==exact
    assert found["rows"]==3 and found["whole"]==1 and found["contents"]==1
    assert [s["rows"] for s in found["sources"]]==[1,0,1,1]
    assert all(row["paths"]==["docs2/report"] and row["size"]==len(old) for row in found["items"])
    assert not versions(exe,work,pins,[],*scoped,"--directory","docs")["rows"]
    assert not versions(exe,work,pins,[],"--folder-contains","report")["rows"]
    assert not versions(exe,work,pins,[],"--folder-contains","DOCS")["rows"]
    literal = versions(exe,work,pins,[],"--folder-contains","oc","--name","report")
    assert literal["rows"]==4 and literal["contents"]==1
    assert set(literal["items"][0]["paths"])=={"docs/report","docs2/report"}
    assert literal["items"][1]["paths"]==["docs/report"]
    bad = [("--folder-contains",q) for q in ("","a/b","a\\b","x:y","x"*4097)]
    bad += [("--folder-contains","b","--folder-contains","c"),
            ("--folder-contains","b","--object","1"),("--folder-contains","b","--path","docs/report"),
            ("--folder-contains","b","--name","z","--suffix","z"),("--folder-contains","b","--directory","../docs")]
    for flags in bad:
        versions(exe,work,pins,[],*flags,fail=True)
    bad_pin = pins[-1][:-1]+("a" if pins[-1][-1]!="a" else "b")
    versions(exe,work,[*pins[:-1],bad_pin],[],*scoped,"--limit",1,fail=True)
    if prior:
        versions(prior,work,pins,[],*scoped,fail=True)
        assert versions(prior,work,pins,["docs2/report"])==found
        print("folder prior exact",found["rows"])
    assert snapshot(work)==before
    print(TAG,"aliases",len(pins),found["rows"],found["whole"],literal["rows"],len(bad)+1)


def measure(exe,root,n,wanted,count,trial,prior=None):
    disk = root/"fs"
    with disk.open("xb") as stream:
        stream.truncate(48<<20)
    tool("mkfs.ext4","-q","-F","-b",4096,disk)
    ids = set(range(wanted-1))|{n-1}
    lines = ["mkdir /projects"]
    truth = {}
    for i in range(n):
        label = ("North" if i in ids else "South")+f"-{i:04d}"
        d = "projects/"+label
        path = d+"/archive/report.csv"
        body = shake_256(path.encode()).digest(96+i%7)
        src = root/f"input-{i}"
        src.write_bytes(body)
        lines.extend([f"mkdir /{d}",f"mkdir /{d}/archive",f"write {src} /{path}"])
        truth[path] = (len(body),i in ids)
    lines.extend([f"write {src} /North-report.csv",f"write {src} /projects/North-report.csv"])
    tool("debugfs","-w","-f","-",disk,data=("\n".join(lines)+"\n").encode())
    j = Pair(exe,root,disk.read_bytes())
    p = j.plan(*EXT,"--list-only")
    r = j.run(p)
    j.src.rename(j.root/"offline")
    saved = snapshot(j.work)
    expect = {}
    for row in r["candidates"]:
        path, = [a["path"] for a in row["file"]["links"] if a["proven"]]
        if path in truth:
            assert path not in expect and truth[path][0]==row["file"]["size"]
            expect[path] = row["id"]
    assert set(expect)==set(truth)
    answer = sorted((k,expect[k],v[0]) for k,v in truth.items() if v[1])
    args = ["versions","--work",j.work,"--job"]
    def pages(bin,flags):
        at = 0
        key = p["id"]
        hits,outputs = [],[]
        while True:
            raw = output(bin,*args,key,"--brief",*flags,"--limit",64,"--offset",at)
            response = json.loads(raw)
            assert response["whole"]==response["contents"]==0
            if at==0:
                key += "@"+response["sources"][0]["snapshot"]
            assert key == p["id"]+"@"+response["sources"][0]["snapshot"]
            outputs.append(raw)
            for hit in response["hits"]:
                path, = hit["paths"]
                assert hit["source"]==0 and hit["delivery"]["grade"]=="listed"
                hits.append((path,hit["candidate_id"],hit["size"]))
            at = response.get("next")
            if not at:
                assert len(hits)==response["rows"]
                break
            assert at==len(hits)<response["rows"]
        return outputs,hits

    full,seen = pages(prior or exe,("--name","report.csv"))
    selected,got = pages(exe,SEARCH)
    assert sorted(seen)==sorted((path,expect[path],size) for path,(size,_) in truth.items())
    assert sorted(x for x in seen if "North" in x[0].rsplit("/",1)[0])==sorted(got)==answer
    assert len(got)==wanted and len(full)==(n+63)//64 and len(selected)==(wanted+63)//64
    summary = json.loads(output(exe,*args,p["id"],"--folder-contains","North","--summary"))
    assert summary["rows"]==wanted and "hits" not in summary and "items" not in summary
    assert saved==snapshot(j.work)
    if count:
        projection = json.dumps(answer,separators=(",",":"),ensure_ascii=False).encode()
        print("folder tokens",trial,n,wanted,len(full),len(selected),
              sum(map(count,full)),sum(map(count,selected)),count(projection),flush=True)
    else:
        print(TAG,"volume",n,wanted,len(full),len(selected))


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    prior = count = None
    if sys.argv[2:]==["--tokens"]:
        assert os.environ.get("TIKTOKEN_CACHE_DIR")
        import tiktoken
        import tiktoken.load
        tiktoken.load.read_file = offline
        assert tiktoken.__version__=="0.12.0"
        enc = tiktoken.get_encoding("o200k_base")
        count = lambda b: len(enc.encode_ordinary(b.decode()))
    else:
        if len(sys.argv)>2:
            prior = Path(sys.argv[2]).resolve()
        with TemporaryDirectory() as d:
            aliases(exe,prior,Path(d))
    for trial in range(1,4 if count else 2):
        for n,k in ((1,1),(16,3),(96,3),(512,3),(130,65)):
            with TemporaryDirectory() as d:
                measure(exe,Path(d),n,k,count,trial,prior)

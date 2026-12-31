"""ET08w. Compare historical file names with independent pre-delete records."""
import gzip
from hashlib import sha256
import json
import os
from collections import Counter
from pathlib import Path
import sys
from tempfile import TemporaryDirectory, mkdtemp

from acceptance import cli, digest, run_job
from directory import changed, exercise, identity, make
from directory_coverage import COUNT, EXT, HISTORY, NARROW, TREE
from directory_hints import job, output, pages, state
from directory_snapshot import PIN
from directoryhistory import fix_record, records
from extmeta import fix_inode, inode, put16, u16, u32
from historical import fix_log_tag, physical_pages
from restart import encoded
from xfsdevices import require_lab

TAG = "ET08w"
FILES = "--directory-file-history"
FLAGS = (*EXT, HISTORY, FILES)


def ordinary(exe, data, paths):
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        s,c,r = run_job(exe,root,data,["--driver","ext4"])
        assert s["status"]=="completed" and len(c)==len(r)==len(paths)
        for item in c:
            file = item["file"]
            link, = file["links"]
            assert link["path"] == paths[file["key"]["object"]]
            assert link["visibility"]=="deleted" and not link["proven"]
        blobs = Counter((root/"out"/("job-"+s["job_id"])/v["file"]).read_bytes() for v in r)
        assert blobs == Counter(b"sample-" + p.encode() for p in paths.values())
        return len(blobs)


def proofs(data,d,size):
    locations = physical_pages(data)
    mapping,_ = records(data,size)
    length = u16(data,1024+88)
    for x in d["entries"]:
        proof = x["file_release"]
        page = d["pages"][x["page"]]
        j = page["journal"]
        current = d["pages"][j["home_page"]]
        assert x["kind"]=="file" and x["target"]=="deleted" and x["evidence"]=="journal" and "release" not in x
        assert page["owner"]==current["owner"] and page["generation"]==current["generation"]
        assert j["release_sequence"]==(j["sequence"]+1)%(1<<32) and not j.get("verified_between")
        assert locations[j["log_block"]]*size == page["offset"] == mapping[j["sequence"],current["offset"]//size][2]
        after, home = j["after_offset"],current["offset"]
        assert after==mapping[j["release_sequence"],home//size][2] and data[after:after+size]==data[home:home+size]
        offset = x["offset"]
        number = int(x["object"])
        assert u32(data,offset)==number and data[offset+7]==1
        assert data[offset+8:offset+8+data[offset+6]]==bytes.fromhex(x["name_hex"])
        now = inode(data,number)
        a,b = proof["before_record"],proof["after_record"]
        assert proof["current_record"]==now and proof["record_size"]==length
        assert mapping[j["sequence"],now//size][2]+now%size==a
        assert mapping[j["release_sequence"],now//size][2]+now%size==b
        assert data[b:b+length]==data[now:now+length]
        assert u16(data,a+26)==1 and not u32(data,a+20)
        assert u16(data,b+26)==0 and u32(data,b+20)!=0 and not u32(data,b+4)
        assert str(u32(data,a+100))==str(u32(data,b+100))==proof["generation"]!="0"


def retain(root, size, data, truth, report, summary):
    """Only called on a failed, unmounted, locally generated lab fixture."""
    require_lab()
    if (not root.is_absolute() or root.resolve(strict=True) != root or not root.is_dir()
            or root.stat().st_uid != os.geteuid() or root.stat().st_mode & 0o077):
        raise ValueError("Need a private evidence directory owned by the lab user")
    target = Path(mkdtemp(dir=root, prefix=f"ext4-names-{size}-"))
    rows = sorted((n, parent, name.hex()) for n, parent, name in truth)
    blobs = {"image": data, "truth.json": json.dumps(rows).encode(),
             "report.json": json.dumps(report, sort_keys=True).encode()}
    hashes = {}
    for name, value in blobs.items():
        with gzip.open(target/(name+".gz"), "xb", compresslevel=1) as out:
            out.write(value)
        hashes[name] = sha256(value).hexdigest()
    # Mark the set complete only after all three files have been closed.
    with (target/"summary.json").open("x") as out:
        json.dump(dict(summary, sha256=hashes), out, sort_keys=True)
    return target.name


def check_names(size, data, truth, report):
    deleted = {row for row in truth if row[2].startswith(b"draft-")}
    actual = identity(report)
    count = len(report.get("entries", []))
    if report.get("status") == "completed" and actual == deleted and count == len(deleted) == 145:
        return
    summary = dict(block_size=size, status=report.get("status"), entries=count,
                   distinct=len(actual), expected=len(deleted), missing=len(deleted-actual),
                   extra=len(actual-deleted), duplicates=count-len(actual),
                   issues=len(report.get("issues", [])))
    try:
        mapping, commits = records(data, size)
        summary.update(commits=sorted(commits), pages=dict(Counter(i for i, _ in mapping)))
    except Exception as exc:
        # Failure to decode the journal must not suppress the original assertion.
        summary.update(journal_error=type(exc).__name__)
    failure = AssertionError("ext4 file history " + json.dumps(summary, sort_keys=True))
    directory = os.getenv("DRE_EXT4_EVIDENCE")
    if directory:
        try:
            saved = retain(Path(directory), size, data, truth, report, summary)
            failure.add_note("Saved synthetic evidence in " + saved)
        except Exception as exc:
            failure.add_note("Synthetic evidence not saved: " + type(exc).__name__)
    raise failure


def compare(exe,old,size):
    data,truth = make(size,"removed-files")
    deleted = {r for r in truth if r[2].startswith(b"draft-")}
    labels = {i:name for i,parent,name in truth if name.startswith(b"case-")}
    paths = {i:(labels[parent]+b"/"+name).decode() for i,parent,name in deleted}
    assert len(deleted)==len(paths)==145 and len(labels)==73
    with job(old or exe, data, *EXT, HISTORY) as ref:
        before = state(ref)
        cmd = ("query", *ref, COUNT)
        if old:
            assert output(old,*cmd)==output(exe,*cmd)
        assert cli(exe,*cmd)["observed_names"]==0 and state(ref)==before
    normal = ordinary(exe,data,paths)
    if old:
        assert ordinary(old,data,paths)==normal
    measured = []
    d,_ = exercise(exe,data,HISTORY,FILES,live=False,retry=True,measurements=measured)
    check_names(size, data, truth, d)
    assert sum("journal" in page for page in d["pages"])==73
    proofs(data,d,size)
    with job(exe,data,*FLAGS,NARROW) as ref:
        mark=state(ref)
        cmd=("query",*ref)
        grouped=cli(exe,*cmd,COUNT)
        assert not grouped["gap_groups"] and grouped["observed_names"]==219
        seal=(PIN,grouped["snapshot"])
        stats,rows,_=pages(exe,ref,*seal,"--hint-evidence","journal","--hint-kind","file","--hint-chain","rooted")
        assert stats["rows"]==145 and {x["object"]:x["display_path"] for x in rows}==paths
        refs=[x["entry_refs"][0] for x in rows]
        for start in range(0,len(rows),64):
            chosen=refs[start:start+64]
            reply=cli(exe,*cmd,*seal,"--directory-entries",",".join(map(str,chosen)))
            assert all(v["entry"].get("file_release") and v["chain"]=="rooted" for v in reply["items"])
        assert state(ref)==mark
    print(TAG,"names",size,0,len(deleted),len(labels),len(rows),normal,flush=True)
    if size==4096:
        grants(exe,data,d)
        faults(exe,data,d)


def mixed(exe,width):
    data,truth=make(width,"mixed-files")
    target={b"removed",b"\xff-old","删除.txt".encode()}
    subset={x for x in truth if x[2] in target}
    with job(exe,data,*FLAGS,NARROW) as ref:
        cmd=("query",*ref)
        d=cli(exe,*cmd)["directories"]
        files=[x for x in d["entries"] if "file_release" in x]
        dirs=[x for x in d["entries"] if "release" in x]
        assert len(files)==3 and len(dirs)==1,(width,d.get("issues",[])[:2],len(files),len(dirs))
        assert {x["page"] for x in files}=={dirs[0]["page"]}
        assert dirs[0]["display"]=="sub"
        assert {(x["object"],d["pages"][x["page"]]["owner"],bytes.fromhex(x["name_hex"])) for x in files}==subset
        expected=subset | {x for x in truth if x[2] in {b"project",b"sub",b"inside"}} | {("11","2",b"lost+found")}
        assert identity(d)==expected
        seal=cli(exe,*cmd,COUNT)["snapshot"]
        _,rows,_=pages(exe,ref,PIN,seal,"--hint-evidence","journal","--hint-kind","file")
        assert len(rows)==3
        _,rows,_=pages(exe,ref,PIN,seal,"--hint-evidence","journal","--hint-name-hex",b"\xff-old".hex())
        assert len(rows)==1 and len(rows[0]["entry_refs"])==1
        item=cli(exe,*cmd,PIN,seal,"--directory-entry",rows[0]["entry_refs"][0])
        assert item["entry"]["file_release"] and item["entry"]["name_hex"]==b"\xff-old".hex()
        assert item["chain"]=="rooted" and not any(x["kind"]=="file" and x["target"]=="allocated" for x in d["entries"])
        print(TAG,"shared",width,len(files),len(dirs),len(expected),flush=True)


def grants(exe,data,d):
    need=len(d["pages"])+len(d["entries"])
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        x,w,o,p=(root/k for k in ("disk","work","out","plan"))
        x.write_bytes(data)
        x.chmod(0o400)
        w.mkdir()
        o.mkdir()
        base=("plan","--source",x,"--work",w,"--output",o)
        bad=((*EXT,FILES),("--driver","ext4",FILES,HISTORY),(*FLAGS,"--list-only"),
             (*FLAGS,"--save-index"),(*FLAGS,"--method","normal"),
             ("--driver","xfs","--inspect-directories",HISTORY,FILES),
             (*FLAGS,NARROW,"--include-live"))
        for opts in bad:
            output(exe,*base,*opts,fail=True)
        prior=cli(exe,*base,*EXT,HISTORY)
        plan=cli(exe,*base,*FLAGS)
        assert prior["id"]!=plan["id"] and "+directory-files/1" not in prior["algorithm"]
        assert plan["request"]["directory_file_history"] and "+directory-files/1" in plan["algorithm"]
        p.write_text(json.dumps(plan))
        output(exe,"run","--plan",p,"--approve",prior["id"],fail=True)
        assert not list(o.iterdir()) and not list(w.iterdir())
        auth=("--plan",p,"--approve",plan["id"])
        cli(exe,"run",*auth)
        cmd=("query","--work",w,"--job",plan["id"])
        snap=cli(exe,*cmd,COUNT)["snapshot"]
        path=w/("job-"+plan["id"])/"state.json"
        saved=path.read_bytes()
        env=json.loads(saved)
        body=env["body"]
        report=body["report"]["directories"]
        entry=report["entries"][0]
        proof=entry["file_release"]
        proof["current_record"]=proof["after_record"]
        body["source_digest"]=digest(encoded(report))
        env["digest"]=digest(encoded(body))
        try:
            path.write_bytes(encoded(env))
            output(exe,*cmd,COUNT,fail=True)
            output(exe,"resume",*auth,fail=True)
        finally:
            path.write_bytes(saved)
        cli(exe,"resume",*auth)
        output(exe,*cmd,COUNT,PIN,snap,fail=True)
        assert not list(o.iterdir()) and x.read_bytes()==data
    exact,_=exercise(exe,data,HISTORY,FILES,"--max-candidates",need,live=False)
    assert exact==d
    exercise(exe,data,HISTORY,FILES,"--max-candidates",need-1,live=False,fail=True)
    print(TAG,"scope",len(bad),2,2,1,flush=True)


def faults(exe,raw,d):
    size=4096
    mapping,commits=records(raw)
    entry=d["entries"][0]
    number=int(entry["object"])
    current=inode(raw,number)
    page=d["pages"][entry["page"]]
    j=page["journal"]
    prior,later=j["sequence"],j["release_sequence"]
    expected=identity(d)
    key=next(k for k in expected if k[0]==str(number))
    checked=[]

    def verify(label,buf,removed=None,*opts):
        sample,_=exercise(exe,buf,HISTORY,FILES,*opts,live=False)
        actual=identity(sample)
        assert key not in actual and actual<=expected, (label,sample.get("issues",[])[:1])
        if removed is not None:
            assert expected-actual==removed,(label,len(expected-actual),sample.get("issues",[])[:2])
        checked.append(label)

    for seq in (prior,later):
        verify("commit",changed(raw,commits[seq]+16),expected)
    verify("parent",changed(raw,page["offset"]+12),expected)
    verify("next",changed(raw,j["after_offset"]+12),expected)
    verify("gap",raw,None,"--gap",f"{entry['offset']+8}:1")
    for seq,at in ((prior,144),(later,144),(later,20)):
        buf=bytearray(raw)
        desc,tag,block=mapping[seq,current//size]
        base=block+current%size
        buf[base+at]^=1
        fix_record(buf,number,base)
        fix_log_tag(buf,desc,tag,block)
        verify("record",buf,{key})
    buf=bytearray(raw)
    desc,tag,block=mapping[prior,current//size]
    base=block+current%size
    put16(buf,base+26,2)
    fix_record(buf,number,base)
    fix_log_tag(buf,desc,tag,block)
    verify("links",buf,{key})
    buf=bytearray(raw)
    buf[current+144]^=1
    fix_inode(buf,number)
    verify("current",buf,{key})
    for seq in (prior,later):
        buf=bytearray(raw)
        group,idx=divmod(number-1,u32(raw,1024+40))
        desc,tag,block=mapping[seq,u32(raw,size+group*u16(raw,1024+254)+4)]
        buf[block+idx//8]^=1<<(idx%8)
        fix_log_tag(buf,desc,tag,block)
        verify("map",buf)
    print(TAG,"faults",len(checked),len(expected)-1,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    old=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for width in (1024,2048,4096):
        compare(exe,old,width)
        mixed(exe,width)

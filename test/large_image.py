"""PF01g. Recover known files on isolated, sparse, regular images only."""
import gzip
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory
import time

from acceptance import cli,digest
from restart import Job,snapshot

M=1<<20
G=1<<30
T=1<<40


def payload(k):
    return gzip.compress(bytes((k*17+i*31)%251 for i in range(2049+k*41)),mtime=0)


def mark(path):
    s=path.stat()
    return s.st_dev,s.st_ino,s.st_size,s.st_mtime_ns,s.st_ctime_ns,s.st_blocks


def execute(exe,plan,job,work,stats,interval,tag):
    # Monitor the first *persisted* signature, not the first exported
    # file or the instant of the in-memory match.
    state=work/("job-"+job)/"state.json"
    start=time.monotonic_ns()
    observed=0
    first=0
    peak=0
    last=-1
    args=["timeout","-k","10","7200","/usr/bin/time","-o",stats,"-f","%M %U %S",
          exe,"run","--plan",plan,"--approve",job]
    with subprocess.Popen(args,stdout=subprocess.PIPE,stderr=subprocess.PIPE) as proc:
        while True:
            try:
                out,err=proc.communicate(timeout=interval)
                break
            except subprocess.TimeoutExpired:
                try:
                    raw=state.read_bytes()
                except FileNotFoundError:
                    continue
                body=json.loads(raw)["body"]
                peak=max(peak,len(raw))
                now=(time.monotonic_ns()-start)//1000000
                if not first and any(x.get("headers") for x in body["markers"].get("groups",())):
                    first=now
                current=body["cursor"]//(128*G)
                if current!=last:
                    print(tag,"observed",now,first,body["cursor"],flush=True)
                    last=current
                observed+=1
        ms=(time.monotonic_ns()-start)//1000000
        ret=subprocess.CompletedProcess(args,proc.returncode,out,err)
    return ret,ms,first,peak,observed


def full(exe,size,*,scan_with_hash=False,tag=None):
    tag=tag or ("PF01h" if scan_with_hash else "PF01g")
    opts=("--scan-with-hash",) if scan_with_hash else ()
    passes=1 if scan_with_hash else 2
    # Only this fixture is eligible for a whole-image scan. The image
    # consists of three small files and logical zeros between them.
    with TemporaryDirectory() as td:
        root=Path(td)
        src,work,out,plan,stats=(root/x for x in ("source","work","out","plan","stats"))
        work.mkdir()
        out.mkdir()
        objects=[payload(i) for i in range(3)]
        offsets=[4*M-1,((size//2)//M)*M-2,size-len(objects[-1])]
        with src.open("xb") as f:
            for x,y in zip(offsets,objects,strict=True):
                f.seek(x)
                f.write(y)
        src.chmod(0o400)
        before=mark(src)
        assert before[2]==size and before[-1]*512<64*1024
        p=cli(exe,"plan","--source",src,"--work",work,"--output",out,"--driver","gzip",
              "--max-read",passes*size+64*M,*opts)
        plan.write_text(json.dumps(p))
        print(tag,"start",size,before[-1]*512,*offsets,flush=True)
        run,ms,first,peak,observed=execute(exe,plan,p["id"],work,stats,0.2 if size>T else 0.02,tag)
        if run.returncode:
            print(tag,"failed",size,ms,run.stderr[-360:])
            print(str(cli(exe,"diagnose","--work",work,"--job",p["id"]))[:520])
        run.check_returncode()
        r=cli(exe,"query","--work",work,"--job",p["id"])
        s=r["summary"]
        print(tag,"result",size,ms,stats.read_text().strip(),s.get("scanned"),s.get("read_bytes"),s.get("written"),flush=True)
        assert json.loads(run.stdout)==s and s["scanned"]==size and not s["unscanned"]
        assert s["status"]=="completed" and passes*size<=s["read_bytes"]<passes*size+64*M
        assert s["delivered"]==s["candidates"]==3 and s["written"]==sum(map(len,objects))
        dest=out/("job-"+p["id"])
        assert len(list(dest.iterdir()))==3
        for x,y,a,b in zip(offsets,objects,r["candidates"],r["receipts"],strict=True):
            assert a["region"]==dict(offset=x,length=len(y)) and a["grade"]=="verified"
            assert a["content"][0]["physical"]==x and b["candidate_id"]==a["id"]
            assert (dest/b["file"]).read_bytes()==y and b["verified"] and b["sha256"]==digest(y)
        assert before==mark(src)
        with src.open("rb") as opened:
            for x,y in zip(offsets,objects,strict=True):
                assert os.pread(opened.fileno(),len(y),x)==y
        print(tag,"checkpoints",size,first,peak,observed,flush=True)
        print(tag,"full",size,before[-1]*512,ms,stats.read_text().strip(),s["scanned"],s["read_bytes"],
              s["delivered"],s["written"],sum(x.stat().st_size for x in work.rglob("*") if x.is_file()),flush=True)
        return s["read_bytes"],r["candidates"],r["receipts"]


def high(exe,driver,offset):
    from ext4 import kernel_image
    from fsranges import evidence
    if driver=="gzip":
        data=bytearray(8*M)
        expected=[payload(i) for i in range(3)]
        for at,obj in zip((M-1,4*M-2,len(data)-len(expected[2])),expected,strict=True):
            data[at:at+len(obj)]=obj
    else:
        data=kernel_image(driver)
        expected=[b"DRE-kernel-data\n"*8192+b"EndOfRecord",b"",b"abc"]
    with TemporaryDirectory() as td:
        root=Path(td)
        src=root/"source"
        left=payload(11)
        right=payload(12)
        with src.open("xb") as f:
            f.seek(offset-len(left))
            f.write(left)
            f.write(data)
            f.write(right)
        src.chmod(0o400)
        before=mark(src)
        assert before[2]==offset+len(data)+len(right) and before[-1]*512<=len(data)+3*4096
        spec=dict(members=[dict(id="m",path=str(src),read=dict(offset=offset,length=len(data)))],target="m")
        j=Job(exe,None,root/"job",spec,("--driver",driver,"--max-read",8*len(data)))
        p=j.plan("--save-index")
        j.call("run",p)
        r=j.report(p)
        files=j.files(p,r)
        print("PF01g files",driver,r["summary"].get("status"),list(map(len,files)),flush=True)
        assert sorted(files)==sorted(expected)
        if driver=="xfs":
            part,=[a for a in r["candidates"] if a["grade"]=="partial"]
            assert part["readable"]==2*M and part["disposition"]=="withheld"
            assert r["summary"]["status"]=="partial"
            assert [(a["offset"],a["length"],a["state"]) for a in part["content"]]==[
                (0,M,"data"),(M,M,"missing"),(2*M,M,"data")]
        else:
            assert r["summary"]["status"]=="completed"
        counts=evidence(spec,{"m":(offset,len(data))},r,files)
        assert sum(counts)==sum(map(len,expected))
        key=r["summary"]["index_id"]
        fresh=j.plan("--from-index",key)
        j.call("run",fresh)
        repeated=j.report(fresh)
        assert j.files(fresh,repeated)==files
        assert repeated["receipts"]==r["receipts"] and repeated["candidates"]==r["candidates"]
        with src.open("rb") as stream:
            assert os.pread(stream.fileno(),len(left),offset-len(left))==left
            assert os.pread(stream.fileno(),len(right),offset+len(data))==right
            for i in range(0,len(data),M):
                piece=data[i:i+M]
                assert os.pread(stream.fileno(),len(piece),offset+i)==piece
        assert before==mark(src)
        print("PF01g high",driver,offset,len(data),len(files),sum(counts),r["summary"]["read_bytes"],repeated["summary"]["read_bytes"],flush=True)


def bounds(exe):
    import re
    from preview import Pair
    n=8*M
    start=16*T+513
    with TemporaryDirectory() as td:
        root=Path(td)
        j=Pair(exe,root,b"x")
        j.src.chmod(0o600)
        one,two=payload(6),payload(7)
        other=start+n+17
        with j.src.open("wb") as stream:
            for pos in (start,other):
                stream.seek(pos)
                stream.write(one)
                stream.seek(pos+n-len(two))
                stream.write(two)
        j.src.chmod(0o400)
        before=mark(j.src)
        def opts(where):
            return ("--driver","gzip","--read",f"{where}:{n}")
        keys=[]
        rows=[]
        for pos in (start,other):
            p=j.plan(*opts(pos),"--save-index")
            plan=root/"observed.json"
            plan.write_text(json.dumps(p))
            trace=root/"reads"
            result=subprocess.run(["strace","-f","-qq","-s","0","-P",j.src,"-e","trace=read,readv,pread64,preadv,preadv2","-e","signal=none","-o",trace,
                exe,"run","--plan",plan,"--approve",p["id"]],timeout=40,capture_output=True,check=True)
            r=cli(exe,"query",*j.ref(p))
            s=r["summary"]
            assert json.loads(result.stdout)==s and s["delivered"]==2
            used=0
            for text in trace.read_text().splitlines():
                fields=re.search(r"pread64\(\d+, .*, (\d+), (\d+)\)\s+= (\d+)$",text)
                assert fields,text[:164]
                size,off,got=map(int,fields.groups())
                assert size==got>0 and pos<=off<off+size<=pos+n
                used+=got
            assert used==s["read_bytes"] and 2*n<=used<3*n
            keys.append(s["index_id"])
            rows.append(used)
            out=j.target/("job-"+p["id"])
            assert [x["content"][0]["physical"] for x in r["candidates"]]==[pos,pos+n-len(two)]
            assert [(out/b["file"]).read_bytes() for b in r["receipts"]]==[one,two]
            print("PF01g range",pos,n,used,s["delivered"],s["written"],flush=True)
        assert keys[0]!=keys[1] and rows[0]==rows[1]
        saved=snapshot(j.target)
        for k,pos in enumerate((start,other)):
            p=j.plan(*opts(pos),"--from-index",keys[1-k])
            j.run(p,fail=True)
            assert snapshot(j.target)==saved
            p=j.plan(*opts(pos),"--max-read",n+1024)
            j.run(p,fail=True)
            d=cli(exe,"diagnose",*j.ref(p))
            assert d["stop_code"]=="read_bytes" and d["read_bytes"]==n+1024
            assert d["unscanned"]==n and not d["output_files"] and not d["finished"]
            assert snapshot(j.target)==saved
        assert before==mark(j.src)
        print("PF01g bounds",2,2,n+1024,n,flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0 and sys.platform=="linux"
    exe=Path(sys.argv[1]).resolve()
    bounds(exe)
    full(exe,T+513 if os.getenv("DRE_TIB_SCAN")=="1" else 4*G+513)
    if os.getenv("DRE_PRIVATE_MOUNT")=="1":
        for i,driver in enumerate(("gzip","ext4","ntfs","xfs")):
            high(exe,driver,16*T+513+i)

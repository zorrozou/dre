"""S44. Ext4 hard links, independent thin branches and physical read scopes."""
from hashlib import shake_256
import argparse
from collections import Counter
import json
from pathlib import Path
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from ext4 import tool
from lvm import M,PE,START
from lvmbranch import pool
from lvmread import graph
from lvmthin import metadata,install
from restart import Job,compare as same_report
from fsranges import fingerprint
from versions import versions
from trace_files import containers,separate
from trace_reads import CALL,audit,complete_copy,records,trace,IncompleteTrace
from xfsdevices import require_lab


NAMES = ("home","earlier","later")


def image(root):
    disk=root/"volume"
    with disk.open("xb") as f:
        f.truncate(32*M)
    tool("mkfs.ext4","-q","-F","-b","4096",disk)
    bodies=[shake_256(n.encode()).digest(4*PE+73) for n in NAMES]
    other=shake_256(b"sibling").digest(2*PE+79)
    (root/"target").write_bytes(bodies[0])
    (root/"other").write_bytes(other)
    script=f"""mkdir /docs
mkdir /docs2
mkdir /shared
write {root/'target'} /docs/report
ln /docs/report /shared/alias
ln /docs/report /docs/alias2
sif /docs/report links_count 3
write {root/'other'} /docs2/report
"""
    tool("debugfs","-w","-f","-",disk,data=script.encode())
    data=disk.read_bytes()
    begin=data.index(bodies[0])
    assert begin>0 and data.count(other)==1
    images=[data[:begin]+body+data[begin+len(body):] for body in bodies]
    table,raw=pool(images,{})
    meta=metadata(root,table,len(raw)//PE)
    vols=[(name,d,len(data),'    origin = "home"' if d>1 else "")
          for d,name in enumerate(NAMES,1)]
    paths=install(root,meta,raw,vols,dev=40*M)
    middle=(begin+PE-1)//PE+1
    relative=middle*PE-begin
    assert 0<relative<relative+PE<len(bodies[0])
    return paths,table,bodies,other,middle,relative,images


def subtract(windows,lo,hi):
    result=[]
    for a,b in windows:
        if lo>=b or hi<=a:
            result.append((a,b))
            continue
        if a<lo:result.append((a,lo))
        if b>hi:result.append((hi,b))
    return result


def observed(root,limits):
    paths=list(limits)
    by,detached=separate(records(root),paths)
    counts=[audit(by[path],limits[path],None,0) for path in paths if by[path]]
    total=sum(pair[0] for pair in counts)
    calls=sum(pair[1] for pair in counts)
    return total,calls,detached


def review(job,p,active,blocked,body,limits,*,label="SN02c"):
    from samples import args,extract
    from trace_reads import trace_command

    def stats():
        return cli(job.exe,"query","--work",job.work,"--job",p["id"],"--stats")

    state=stats()
    seal=state["snapshot"]
    good=active["id"]+f"@{PE-17}:73"
    outside=blocked["id"]+"@0:21"
    for i,fields in enumerate(([outside],[good,outside])):
        request=args(job,p,seal,fields)
        denial=job.root/("deny"+str(i))
        denial.mkdir()
        result=trace_command(denial,list(limits),[job.exe,*request])
        assert result.returncode==1 and not result.stdout,result.stderr[:145]
        total,calls,detached=observed(denial,limits)
        if not detached:assert total==calls==0
        print(label,"denied",i,total,calls,flush=True)
        if detached:raise IncompleteTrace
        assert stats()==state and not list(job.out.iterdir())
    def take(n,fields):
        root=job.root/("review"+str(n))
        root.mkdir()
        cmd=args(job,p,stats()["snapshot"],fields)
        result=trace_command(root,list(limits),[job.exe,*cmd])
        result.check_returncode()
        response=json.loads(result.stdout)
        total,calls,detached=observed(root,limits)
        assert total==response["read_bytes"]>0
        assert not list(job.out.iterdir())
        if detached:raise IncompleteTrace
        return extract(response),total,calls

    group=[good,active["id"]+"@0:16",active["id"]+f"@{3*PE+93}:39"]
    expected=[body[PE-17:PE+56],body[:16],body[3*PE+93:3*PE+132]]
    before=job.report(p)["summary"]["read_bytes"]
    individual=reads=0
    for i,field in enumerate(group):
        blocks,total,calls=take(i,[field])
        assert blocks==[expected[i]]
        individual+=total
        reads+=calls
    blocks,total,calls=take(3,group)
    assert blocks==expected and total<individual
    assert stats()["preview_usage"]==dict(limit=256,used=256,calls=4)
    assert job.report(p)["summary"]["read_bytes"]==before+total+individual
    return individual,reads,total,calls


def read_counts(root,paths):
    # Compare the piecewise number of physical visits per byte. Adjacent
    # calls inside one visit cancel at their shared boundary.
    by,detached=separate(records(root),paths)
    if detached:raise IncompleteTrace
    result={}
    for path,lines in by.items():
        delta=Counter()
        for line in lines:
            size,at,got=map(int,CALL.fullmatch(line).groups())
            assert size==got>0
            delta[at]+=1
            delta[at+size]-=1
        result[path]={k:v for k,v in delta.items() if v}
    return result


def trial(exe,root,fixture,device,mode,previous=None,same_calls=False):
    paths,table,bodies,other,middle,relative,images=fixture
    body=bodies[device-1]
    spec=graph(paths,NAMES[device-1])
    here=root
    data_at=START+table[device][middle]*PE
    holes={"disk1":[(data_at,PE)]} if mode=="data" else {}
    if mode=="meta":
        holes={"disk0":[(START,4096)]}
    wrapped,limits=containers(here,spec,holes)
    initial=fingerprint(wrapped)
    args=["--driver","ext4","--include-live","--directory","docs"]
    if mode=="alias":args[-1]="shared"
    if mode=="outside":args+=["--match-sha256",digest(other)]
    if mode=="data":args.append("--allow-partial")
    if mode=="preview":args.extend(["--report-only","--preview-budget","256"])
    job=Job(exe,None,here/"job",wrapped,())
    p=job.plan(*args)
    plan=job.root/(p["id"]+".json")
    paths=list(limits)

    # The PV also contains blocks used only by other branches.
    # Even without an injected gap they are outside this view.
    source=paths[1]
    assert source.name=="input1" and wrapped["members"][1]["id"]=="disk1"
    all_ids={v for t in table.values() for v in t.values()}
    excluded=all_ids-set(table[device].values())
    for ident in sorted(excluded):
        at=wrapped["members"][1]["read"]["offset"]+START+ident*PE
        limits[source]=subtract(limits[source],at,at+PE)
    assert len(excluded)==10 and table[device][middle] not in excluded
    if mode=="clean":
        # Change only the selected LV. Approval for the sibling is insufficient.
        from copy import deepcopy
        sibling=deepcopy(wrapped)
        sibling["views"][0]["lvm"]["lv"]=NAMES[device%len(NAMES)]
        different=here/"another.json"
        different.write_text(json.dumps(sibling))
        alt=cli(exe,"plan","--work",job.work,"--output",job.out,"--storage",different,*args)
        assert alt["id"]!=p["id"]
        cli(exe,"run","--plan",plan,"--approve",alt["id"],fail=True)
        assert not list(job.out.iterdir()) and not list(job.work.iterdir())
    result=trace(exe,here,plan,p["id"],paths)
    total,calls,detached=observed(here,limits)
    assert total>0 and calls>0
    if mode=="meta":
        assert result.returncode==1 and b"missing thin page 0" in result.stderr
        assert not list(job.out.iterdir())
        if detached:raise IncompleteTrace
        assert fingerprint(wrapped)==initial
        print("SN02c metadata",device,total,calls,len(excluded),flush=True)
        return
    result.check_returncode()
    report=job.report(p)
    assert json.loads(result.stdout)==report["summary"]
    assert report["summary"]["read_bytes"]==total
    assert report["lvm_assemblies"][0]["thin"]["device_id"]==device
    if previous:
        earlier=Job(previous,None,root/"earlier",wrapped,())
        old=earlier.plan(*args)
        back=trace(previous,earlier.root,earlier.root/(old["id"]+".json"),old["id"],paths)
        assert back.returncode==0,back.stderr[:170]
        reference=earlier.report(old)
        amount,reads,incomplete=observed(earlier.root,limits)
        if incomplete or detached:raise IncompleteTrace
        assert amount==total==reference["summary"]["read_bytes"]
        assert read_counts(earlier.root,paths)==read_counts(here,paths)
        same_report(reference,report)
        assert earlier.files(old,reference)==job.files(p,report)
        print("SN02e compared",device,mode,amount,reads,total,calls,flush=True)
        if same_calls:
            assert 0<calls==reads
        else:
            assert 0<calls<reads
    target,blocked=sorted(report["candidates"],key=lambda x:-len(x["file"]["links"]))
    assert all(l["proven"] for x in (target,blocked) for l in x["file"]["links"])
    assert {l["path"] for l in target["file"]["links"]}=={"docs/report","docs/alias2","shared/alias"}
    assert [l["path"] for l in blocked["file"]["links"]]==["docs2/report"]
    assert blocked["disposition"]=="withheld"
    parts=job.files(p,report)
    rows=report.get("receipts") or []
    assert all(a["candidate_id"]==target["id"] for a in rows)
    assert report["summary"]["status"]==("partial" if mode in ("data","outside") else "completed")
    if mode=="preview":
        assert not parts
        totals=review(job,p,target,blocked,body,limits)
        print("SN02c preview",device,*totals,128,2,flush=True)
    elif mode=="outside":
        assert not parts and target["disposition"]=="withheld"
    elif mode=="data":
        mask=bytearray(len(body))
        for row,part in zip(rows,parts,strict=True):
            start=row["logical"]["offset"]
            assert not any(mask[start:start+len(part)]) and body[start:start+len(part)]==part
            mask[start:start+len(part)]=b"y"*len(part)
        assert mask==b"y"*relative+bytes(PE)+b"y"*(len(body)-relative-PE)
        assert target["grade"]=="partial" and target["readable"]==len(body)-PE
    else:
        assert parts==[body]
        from mdten import compare
        compare(job.root,report,images[device-1],[])
        job.call("resume",p)
        after=job.report(p)
        assert after["receipts"]==rows and job.files(p,after)==parts
        def lookup(item):
            return versions(exe,job.work,[p["id"]],[],"--object",item["file"]["key"]["object"])
        a,=lookup(target)["items"]
        expected={"shared/alias"} if mode=="alias" else {"docs/report","docs/alias2"}
        assert set(a["paths"])==expected and a["sha256"]==digest(body)
        assert lookup(blocked)["rows"]==0
        denied={"shared/alias","docs/report","docs/alias2","docs2/report"}-expected
        assert versions(exe,job.work,[p["id"]],sorted(denied))["rows"]==0
        print("SN02c projected",device,mode,len(expected),len(denied),flush=True)
    assert fingerprint(wrapped)==initial
    if detached:raise IncompleteTrace
    print("SN02c traced",device,mode,total,calls,len(excluded),len(parts),sum(map(len,parts)),flush=True)
    return target["id"],target["file"]["key"]["object"],target["storage_version"]


def main(exe,previous=None,same_calls=False):
    with TemporaryDirectory() as td:
        root=Path(td).resolve()
        fixture=image(root)
        spec=graph(fixture[0])
        initial=fingerprint(spec)
        identity=[]
        for device in range(1,4):
            for mode in ("clean","alias","data","preview","outside","meta"):
                def check():
                    with TemporaryDirectory(dir=root) as d:
                        return trial(exe,Path(d),fixture,device,mode,previous,same_calls)
                answer=complete_copy(check)
                if mode=="clean":
                    identity.append(answer)
                if mode=="alias":
                    assert answer==identity[-1]
        assert fingerprint(spec)==initial
        assert [len(set(col)) for col in zip(*identity,strict=True)]==[3,1,3]
        print("SN02c branches",3,1,3,flush=True)


if __name__=="__main__":
    require_lab()
    parser=argparse.ArgumentParser()
    parser.add_argument("exe",type=Path)
    parser.add_argument("--previous",type=Path)
    parser.add_argument("--same-calls",action="store_true",help="require the same pread count on both versions")
    args=parser.parse_args()
    if args.same_calls and not args.previous:
        parser.error("--same-calls requires --previous")
    main(args.exe.resolve(strict=True),args.previous,args.same_calls)

"""Historical geometry over disposable files. Only run on the remote lab."""
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from lucene import make
from rawtree import leaf, node, fixture, put, prior, recover
from rawsource import make_sparse
from restart import Job

SIZES=[1024,2048,4096,8192,16384,32768,65536]
EXIT={"unique_in_requested_set":0,"no_match":2,"ambiguous":3,"incomplete":1}


def sizes(values):
    return ",".join(map(str,values))


def reference(old,data,requested,origin,length):
    with TemporaryDirectory() as d:
        root=Path(d);disk=root/"input";out=root/"output"
        disk.write_bytes(data);disk.chmod(0o400);out.mkdir()
        p=subprocess.run([old,"--device",disk,"--out",out,"--offset",str(origin),"--length",str(length),
                         "--probe-block-sizes",sizes(requested)],capture_output=True,timeout=120)
        assert p.stdout,(p.returncode,p.stderr[-200:])
        summary=json.loads(p.stdout)
        assert p.returncode==EXIT[summary["selection"]],p.stderr[-300:]
        [manifest]=out.iterdir()
        assert manifest.name==summary["raw_extent_probe_manifest"] and summary["analysis_complete"] and summary["report_complete"]
        records=[json.loads(item) for item in manifest.read_text().splitlines()]
        totals=records[-1]
        assert totals["record"]=="summary" and totals["selection"]==summary["selection"]
        assert totals["data_artifacts"]==totals["output_bytes"]==0
        bysize=[a for a in records if a["record"]=="hypothesis_summary"]
        assert all(x["complete"] for x in bysize) and [x["block_size"] for x in bysize]==sorted(requested)
        assert disk.read_bytes()==data
        return (summary["selection"],summary["selected_block_size"],[x["verified_roots"] for x in bysize],totals["read_bytes"])


def call(exe,mode,plan,p,expect):
    proc=subprocess.run([exe,mode,"--plan",plan,"--approve",p["id"]],capture_output=True,timeout=150)
    assert proc.returncode==EXIT[expect],(mode,proc.returncode,proc.stdout[:450],proc.stderr[-200:])
    s=json.loads(proc.stdout)
    assert s["block_probe"]["selection"]==expect
    assert s["candidates"]==s["written"]==s["delivered"]==0
    return s


def survey(exe,old,data,requested,expected,*,origin=0,length=None,more=(),outdir=False,partial=False):
    if length is None:length=len(data)-origin
    status="incomplete" if partial else ("ambiguous" if len(expected)>1 else ("unique_in_requested_set" if expected else "no_match"))
    winner=expected[0] if not partial and len(expected)==1 else None
    with TemporaryDirectory() as d:
        root=Path(d);disk=root/"input";work=root/"work";out=root/"output";plan=root/"plan"
        disk.write_bytes(data);disk.chmod(0o400);work.mkdir();out.mkdir()
        args=[exe,"plan","--driver","ext4","--source",disk,"--work",work,"--read",f"{origin}:{length}",*more]
        if outdir:args+=["--output",out]
        p=cli(*args,"--probe-block-sizes",sizes(requested))
        assert "+block-probe/" in p["algorithm"] and p["request"]["probe_block_sizes"]==sorted(requested)
        assert cli(*args,"--probe-block-sizes",sizes(reversed(requested)))==p
        plan.write_text(json.dumps(p))
        result=call(exe,"run",plan,p,status)
        q=[exe,"query","--work",work,"--job",p["id"]]
        report=cli(*q)
        assert result==report["summary"]==cli(*q,"--summary")
        assert not report.get("candidates") and not report.get("filesystems") and not report.get("receipts")
        decision=result["block_probe"]
        assert decision.get("matching_block_sizes",[])==expected and decision.get("selected_block_size")==winner
        assert result["status"]==("partial" if partial else "completed")
        rows=report["block_sizes"]
        assert [x["block_size"] for x in rows]==sorted(requested)
        assert [x["block_size"] for x in rows if x["verified_prefixes"]]==expected
        for x in rows:
            n=x["block_size"]
            assert (x["readable_pages"]+x["missing_pages"])*n+x["trailing_bytes"]==length
            assert x["markers"]>=x["decoded_pages"]>=x["roots"]>=x["matching_roots"]
            assert min(8,x["matching_roots"])==len(x.get("examples",[]))
            for a in x.get("examples",[]):
                at=origin+a["offset"]
                assert (at-origin)%n==0 and data[at:at+2]==b"\x0a\xf3" and digest(data[at:at+n])==a["page_sha256"]
        if old:
            check,selected,roots,reads=reference(old,data,requested,origin,length)
            assert (check,selected)==(status,winner),(check,selected,status,winner)
            assert [x["matching_roots"] for x in rows]==roots,([x["matching_roots"] for x in rows],roots)
        else:reads=None
        again=call(exe,"resume",plan,p,status)
        assert again["block_probe"]==decision and cli(*q)["block_sizes"]==rows
        assert not list(out.iterdir()) and disk.read_bytes()==data
        return rows,result["read_bytes"],reads


def combined(active,extra=0):
    data=bytearray(max(active)*80+extra)
    for n in active:
        put(data,n,64,leaf(n,[(0,71,1)]))
        put(data,n,71,make(b"BlockTreeTermsDict",9,b"A"*99))
    return data


def matrix(exe,old):
    for n in SIZES:
        data,body=fixture(n)
        data.extend(bytes(max(0,65536-len(data))))
        rows,used,previous=survey(exe,old,data,SIZES,[n],outdir=True)
        assert next(x for x in rows if x["block_size"]==n)["verified_prefixes"]==1
        print("ET07 probe",n,"7 sizes, charged bytes",used,"reference",previous,flush=True)
    combos=combined([1024,4096,65536],731)
    for request in (SIZES,[1024,4096,65536],[2048,8192],[1024],[4096,32768]):
        expected=sorted(set(request)&{1024,4096,65536})
        rows,used,previous=survey(exe,old,combos,request,expected)
        print("ET07 combined",request,"matched",expected,"charged",used,"reference",previous,flush=True)
    allseven=combined(SIZES)
    rows,used,previous=survey(exe,old,allseven,SIZES,SIZES)
    assert [a["matching_roots"] for a in rows]==[1,2,3,4,5,6,7]
    assert [a["verified_prefixes"] for a in rows]==[1]*7
    # Each smaller aligned node can describe the same file under a larger
    # page hypothesis. Count all verified roots, not just distinct mappings.
    print("ET07 all 7 sizes, 28 supporting roots, 7 distinct mappings",used,"reference",previous,flush=True)
    data=bytes(2<<20)
    _,multi,other=survey(exe,old,data,SIZES,[])
    _,single,_=survey(exe,None,data,[4096],[])
    assert multi==single==len(data)*2
    print("ET07 marker-free 2 MiB one and seven sizes DRE",multi,"reference seven",other,flush=True)
    n=4096
    for bound in (0,1,4,83,84,340,341,65535):
        disk=combined([n])
        struct.pack_into("<H",disk,n*64+4,bound)
        good=0<bound<=340
        survey(exe,old,disk,[n],[n] if good else [])
        expected=[make(b"BlockTreeTermsDict",9,b"A"*99)] if good else []
        recover(exe,disk,n,expected=expected)
        if old:assert prior(old,disk,n)[1]==expected
    print("ET07 8 declared capacities, verified probe and independent delivery",flush=True)

def damaged(exe,old):
    n=4096
    disk=combined([n])
    # Missing unrelated bytes may hide another geometry. Keep apparent
    # positives for examination but emit no selected size.
    rows,_,_=survey(exe,None,disk,SIZES,[n],partial=True,more=["--gap","0:1"])
    assert all(a["missing_pages"]==1 for a in rows)
    survey(exe,None,disk,SIZES,[],partial=True,more=["--gap",f"{n*71+27}:1"])
    limited,_,_=survey(exe,None,disk,SIZES,[],partial=True,more=["--max-record",81])
    assert next(x for x in limited if x["block_size"]==n)["limited"]>0
    survey(exe,None,disk,SIZES,[n],partial=True,more=["--max-record",142])
    disk[71*n+61]^=1
    survey(exe,old,disk,SIZES,[])
    # A marker and the surviving descendants cannot authenticate a missing
    # internal edge. Known structural failure is distinct from an I/O gap.
    disk,_=fixture(n)
    put(disk,n,4,node(n,1,[(0,1),(4,6)]))
    survey(exe,old,disk,SIZES,[])
    print("ET07 origin probe partial reads, clipped records, corruption and missing tree link",flush=True)


def native(exe,old):
    with TemporaryDirectory() as d:
        data,body,nodes,blocks=make_sparse(Path(d))
        n=4096
        minimum=min(blocks+[p[0] for p in nodes])
        source=bytes(minimum*n)+data[minimum*n:]
        assert len(source)==len(data)
        lead=bytes(333)
        rows,used,old_read=survey(exe,old,lead+source+b"x"*201,SIZES,[4096],origin=len(lead),length=len(data))
        row=next(a for a in rows if a["block_size"]==n)
        assert row["matching_roots"]==row["verified_prefixes"]==1
        assert row["examples"][0]["offset"]==nodes[0][0]*n
        assert row["decoded_pages"]==6
        recover(exe,source,n,expected=[body])
        print("ET07 shifted real ext4",len(source),"input",len(body),"bytes, one of seven; DRE read",used,"reference",old_read,flush=True)


def isolation(exe,worker):
    from partitions import make_table,MIB
    from storage import striped
    n=4096
    data=combined([1024,n])
    with TemporaryDirectory() as d:
        root=Path(d)
        disk=root/"input";work=root/"work";out=root/"output"
        work.mkdir();out.mkdir()
        disk.write_bytes(data);disk.chmod(0o400)
        base=[exe,"plan","--source",disk,"--work",work]
        opts=["--driver","ext4","--probe-block-sizes",sizes(SIZES)]
        for raw in ("","0","-4","4096,","1024, 2048","01234","+1024","512","1000","2048,2048","2e3","0x400","1"*130):
            cli(*base,"--driver","ext4","--probe-block-sizes",raw,fail=True)
        for flags in (["--method","normal"],["--probe-block-sizes","4096"],["--include-live"],["--list-only"],["--save-index"],
                      ["--directory","home"],["--allow-partial"],["--check-stream","lucene"],["--match-sha256",digest(data)],
                      ["--driver","xfs"],["--driver","lucene"],["--prior-block-size",n],["--orphan-gap-policy","reject"],
                      ["--layout"],["--find-volumes"],["--read","0:65535"]):
            cli(*base,*opts,*flags,fail=True)
        for driver in ("xfs","lucene"):
            cli(*base,"--driver",driver,"--probe-block-sizes","4096",fail=True)
        assert not list(work.iterdir()) and not list(out.iterdir())
        p=cli(*base,*opts)
        pl=root/"plan";pl.write_text(json.dumps(p))
        other=cli(*base,"--driver","ext4","--probe-block-sizes","4096")
        cli(exe,"run","--plan",pl,"--approve",other["id"],fail=True)
        assert not list(work.iterdir())
        for limits in (["--max-read",len(data)+1],["--max-candidates",1]):
            p=cli(*base,*opts,*limits)
            pl.write_text(json.dumps(p))
            s=call(exe,"run",pl,p,"incomplete")
            assert s["status"]=="budget_exhausted"
            r=cli(exe,"query","--work",work,"--job",p["id"])
            assert not r.get("block_sizes") and not s["block_probe"].get("selected_block_size")
        assert not list(out.iterdir()) and disk.read_bytes()==data
        # Bound to a GPT partition. A valid probe in the neighbour must
        # never supply a competing size or supporting page.
        image,parts=make_table(512,"gpt","start=2048,size=8192,type=linux\nstart=18432,size=8192,type=linux\n")
        for pos,bs in enumerate((2048,4096)):
            payload=combined([bs])
            start=parts[pos]["start"]*512
            image[start:start+len(payload)]=payload
        path=root/"gpt";path.write_bytes(image);path.chmod(0o400)
        for pos,bs in enumerate((2048,4096),1):
            p=cli(exe,"plan","--source",path,"--work",work,*opts,"--partition",pos)
            pl.write_text(json.dumps(p))
            s=call(exe,"run",pl,p,"unique_in_requested_set")
            assert s["block_probe"]["selected_block_size"]==bs
            assert s["read_bytes"]<3*4*MIB
        # An interrupt before the report is persisted must expose no winner.
        spec=striped(root,data,512,4)
        for stage in ("created","block-survey","done"):
            j=Job(exe,worker,root/stage,spec,opts)
            p=j.plan()
            before=j.stop(p,stage)
            if stage!="done":
                assert before["summary"]["block_probe"]["selection"]=="incomplete" and not before.get("block_sizes")
            result=None
            for _ in range(2):
                report=call(exe,"resume",j.root/(p["id"]+".json"),p,"ambiguous")
                assert report["block_probe"]["matching_block_sizes"]==[1024,n]
                rows=j.report(p)["block_sizes"]
                if result:assert rows==result
                result=rows
                assert not list(j.out.iterdir())
        print("ET07 grants, two budgets, two GPT slices, four-member stripe, three exits and zero exports",flush=True)


if __name__=="__main__":
    assert os.environ.get("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    exe=Path(sys.argv[1]).resolve()
    legacy=Path(sys.argv[2]).resolve() if len(sys.argv)==3 else None
    matrix(exe,legacy)
    damaged(exe,legacy)
    native(exe,legacy)
    if worker:=os.environ.get("DRE_RESTART_TEST"):
        isolation(exe,Path(worker).resolve())

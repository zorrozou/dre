"""ET07j. Repeatable evidence selectors for a read-only geometry survey."""
from pathlib import Path
from tempfile import TemporaryDirectory
import gzip
import json
import os
import sys

from acceptance import cli, digest
from blockprobe import SIZES, survey, call, sizes
from lucene import make
from prior_gzip import disk as gzip_image
from prior_zip import disk as zip_image, make_zip
from rawtree import fixture as lucene_image, leaf, put
from restart import Job
from storage import striped
from xfsdevices import require_lab


FORMATS = ("gzip","lucene","zip")
SELECT = "--probe-block-format"
BASE = ["--driver","ext4","--probe-block-sizes",sizes(SIZES)]


def flags(formats):
    return [arg for name in formats for arg in (SELECT,name)]


def originals():
    return {
        "gzip": gzip.compress(b"sample\n"*345,mtime=0),
        "lucene": make(b"BlockTreeTermsDict",9,b"A"*99),
        "zip": make_zip([("table.xml",b"<item>4</item>"*57,8)],comment=b"end"),
    }


def build(groups):
    payload = originals()
    data = bytearray(max(groups)*80)
    for n,names in groups.items():
        for i,name in enumerate(FORMATS):
            if name not in names:
                continue
            assert len(payload[name])<n
            put(data,n,64+i,leaf(n,[(0,71+i,1)]))
            put(data,n,71+i,payload[name])
    return data


def probe(exe,data,names,hit,*,origin=0,extra=(),partial=False,requested=SIZES):
    rows,used,_=survey(exe,None,data,requested,hit,origin=origin,
                       more=[*flags(names),*extra],partial=partial)
    for row in rows:
        assert [x["format"] for x in row["formats"]]==sorted(names)
        for key in ("matching_roots","verified_prefixes"):
            assert row[key]==sum(x[key] for x in row["formats"])
        for sample in row.get("examples",[]):
            assert sample["format"] in names
    return rows,used


def only(row):
    return [(x["format"],x["matching_roots"],x["verified_prefixes"]) for x in row["formats"]]


def singles(exe,prior):
    for name,mk in (("gzip",gzip_image),("lucene",lucene_image),("zip",zip_image)):
        for n in SIZES:
            raw=mk(n)[0]
            buf=bytes(311)+raw+bytes(max(0,65536-len(raw)))
            rows,used=probe(exe,buf,FORMATS,[n],origin=311)
            hit=next(x for x in rows if x["block_size"]==n)
            assert only(hit)==[(k,int(name==k),int(name==k)) for k in FORMATS]
            assert hit["examples"][0]["format"]==name
            probe(exe,buf,[k for k in FORMATS if k!=name],[],origin=311)
            # Old executable and the new default use the same Lucene rule.
            if n in (1024,4096,65536):
                want=[n] if name=="lucene" else []
                legacy,used,_=survey(exe,None,buf,SIZES,want,origin=311)
                assert all("formats" not in r and all("format" not in p for p in r.get("examples",[])) for r in legacy)
                if prior:
                    prev,reads,_=survey(prior,None,buf,SIZES,want,origin=311)
                    assert legacy==prev and used==reads
        print("ET07j singles",name,7,7,3,flush=True)


def mixed(exe):
    data=build({n:FORMATS for n in SIZES})
    rows,used=probe(exe,data,FORMATS,SIZES)
    charged=0
    alone={}
    for name in FORMATS:
        aa,amt=probe(exe,data,[name],SIZES)
        charged+=amt
        alone[name]=aa
    assert used<charged
    for i,r in enumerate(rows):
        # Pages 64,65,66 in a smaller geometry also align in larger
        # geometries when their positions are divisible by that size.
        # Every compatible root for one format describes the same bytes.
        expected=[(name, sum((64+j)*b%SIZES[i]==0 for b in SIZES[:i+1]),1)
                  for j,name in enumerate(FORMATS)]
        assert only(r)==expected
        for name,count,hits in expected:
            single=alone[name][i]
            assert only(single)==[(name,count,hits)]
            assert single["matching_roots"]==count and single["verified_prefixes"]==hits
        for x in r["examples"]:
            assert x in alone[x["format"]][i].get("examples",[])
    roots=sum(r["matching_roots"] for r in rows)
    hits=sum(r["verified_prefixes"] for r in rows)
    assert (roots,hits)==(48,21)
    print("ET07j mixed",len(data),roots,hits,charged,used,flush=True)
    choices={1024:("gzip",),4096:("lucene",),65536:("zip",)}
    data=build(choices)
    for k in (("gzip",),("zip",),("lucene",),("gzip","zip"),FORMATS):
        targets=[n for n,v in choices.items() if v[0] in k]
        probe(exe,data,k,targets)
    print("ET07j subsets",5,flush=True)


def faults(exe):
    n=4096
    for name,mk in (("gzip",gzip_image),("zip",zip_image)):
        raw,body,plain=mk(n)
        def one(buf,hit=True,partial=False,*extra):
            rows,_=probe(exe,buf,[name],[n] if hit else [],extra=extra,partial=partial,requested=[n])
            return rows[0]
        assert one(raw,True,False,"--max-expanded",len(plain))["verified_prefixes"]==1
        assert one(raw,False,True,"--max-expanded",len(plain)-1)["limited"]>0
        assert one(raw,False,True,"--max-record",len(body)-1)["limited"]>0
        assert one(raw,True,True,"--gap","0:1")["missing_pages"]==1
        assert one(raw,False,True,"--gap",f"{12*n+2}:1")["unavailable"]>0
        corrupt=raw.copy()
        corrupt[12*n+4]^=1
        # A shorter root still describes a plausible prefix, but its only
        # complete continuation failed CRC. A different end remains unknown.
        assert one(corrupt,False,True)["unavailable"]==1
        complete=corrupt.copy()
        put(complete,n,1,leaf(n,[(0,19,1),(1,12,1),(2,8,1),(3,15,1)]))
        put(complete,n,3,bytes(n))
        put(complete,n,4,bytes(n))
        assert one(complete,False)["unavailable"]==0
        lost=raw.copy()
        put(lost,n,4,bytes(n))
        assert one(lost,False,True)["unavailable"]>0
        # An additional, fully covered leaf must not manufacture a gap.
        extra=raw.copy()
        put(extra,n,7,leaf(n,[(0,19,1),(1,12,1)]))
        assert one(extra)["unavailable"]==0
        print("ET07j fault",name,9,flush=True)


def grants(exe,prior):
    n=4096
    data=build({n:FORMATS})
    with TemporaryDirectory() as t:
        root=Path(t)
        src=root/"source"
        src.write_bytes(data)
        src.chmod(0o400)
        work=root/"work"
        work.mkdir()
        common=["plan","--source",src,"--work",work]
        choice=flags(FORMATS)
        bad=[
            [SELECT,"gzip"],["--driver","ext4",SELECT,"zip"],["--driver","ext4","--probe-backups",SELECT,"zip"],
            [*BASE,SELECT,""],[*BASE,SELECT,"GZIP"],[*BASE,SELECT,"zip,gzip"],[*BASE,SELECT,"fake"],
            [*BASE,*flags(["zip","zip"])],[*BASE,*choice,"--method","raw-zip-tree"],
            [*BASE,*choice,"--prior-block-size",n],[*BASE,*choice,"--save-index"],
            [*BASE,*choice,"--allow-partial"],[*BASE,*choice,"--directory","foo"],
            [*BASE,*choice,"--match-sha256",digest(data)],[*BASE,*choice,"--check-stream","zip"],
            [*BASE,*choice,"--probe-backups"],[*BASE,*choice,"--max-expanded",-1],
            ["--driver","xfs","--probe-block-sizes","4096",SELECT,"gzip"],
        ]
        for opts in bad:
            cli(exe,*common,*opts,fail=True)
        p=cli(exe,*common,*BASE,*choice)
        assert p["request"]["probe_block_formats"]==list(FORMATS)
        assert "+block-probe/2" in p["algorithm"]
        assert p==cli(exe,*common,*BASE,*flags(reversed(FORMATS)))
        other=[cli(exe,*common,*BASE,*opts)
               for opts in ([],flags(["zip"]),[*choice,"--max-expanded",512])]
        assert "+block-probe/1" in other[0]["algorithm"]
        assert len({v["id"] for v in [p,*other]})==4
        path=root/"plan"
        path.write_text(json.dumps(p))
        for v in other:
            cli(exe,"run","--plan",path,"--approve",v["id"],fail=True)
        if prior:
            cli(prior,*common,*BASE,*choice,fail=True)
            cli(prior,"run","--plan",path,"--approve",p["id"],fail=True)
        assert not list(work.iterdir())
        for extra in (["--max-candidates",2],["--max-read",len(data)+10]):
            limited=cli(exe,*common,*BASE,*choice,*extra)
            path.write_text(json.dumps(limited))
            s=call(exe,"run",path,limited,"incomplete")
            assert s["status"]=="budget_exhausted" and not s["block_probe"].get("selected_block_size")
            report=cli(exe,"query","--work",work,"--job",limited["id"])
            assert not report.get("block_sizes") and not report.get("receipts")
        assert src.read_bytes()==data
        print("ET07j grants",len(bad),4,3,2,flush=True)


def interruptions(exe,worker):
    data=build({1024:("gzip",),4096:("zip",)})
    opts=[*BASE,*flags(FORMATS)]
    with TemporaryDirectory() as t:
        root=Path(t)
        spec=striped(root,data,512,4)
        expected=None
        for stage in ("created","block-survey","done"):
            j=Job(exe,worker,root/stage,spec,opts)
            p=j.plan()
            before=j.stop(p,stage)
            if stage!="done":
                assert before["summary"]["block_probe"]["selection"]=="incomplete" and not before.get("block_sizes")
            for _ in range(2):
                rep=call(exe,"resume",j.root/(p["id"]+".json"),p,"ambiguous")
                assert rep["block_probe"]["matching_block_sizes"]==[1024,4096]
                rows=j.report(p)["block_sizes"]
                if expected is not None:
                    assert rows==expected
                expected=rows
                assert not list(j.out.iterdir())
        assert [r["formats"][0]["verified_prefixes"] for r in expected]==[1,0,0,0,0,0,0]
        assert [r["formats"][2]["verified_prefixes"] for r in expected]==[0,0,1,0,0,0,0]
        print("ET07j stripes",4,3,6,flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    old=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None
    mixed(exe)
    faults(exe)
    grants(exe,old)
    if worker:=os.environ.get("DRE_RESTART_TEST"):
        interruptions(exe,Path(worker).resolve(strict=True))
    singles(exe,old)

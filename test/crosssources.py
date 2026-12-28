"""Cross-source checks for the 21 XFS registrations, with embedded members."""
from collections import Counter
from pathlib import Path
import os
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial
from ext4 import tool
from freecarves import xfs_files
import innodb
import mp4boxes
import pgpages
import pgwal
import rpmpackages
import streams
import xfscases


def corpus():
    group=xfscases.originals()
    group.update(X017=("rpm",rpmpackages.package()),X019=("innodb",innodb.build()),
                 X020=("pgwal",pgwal.segment()),X021=("pgheap",pgpages.page(checks=True)))
    assert len(group)==21
    group["png-copy"]=group["X002"]
    group["mp4-other"]=("mp4",mp4boxes.classic(lengths=(11,20,71)))
    assert group["mp4-other"]!=group["X015"]
    m=bytearray(b"C"*65521)
    positions={}
    for key,(driver,b) in group.items():
        m.extend(b"."*79)
        where=len(m)
        positions[where]=(driver,b)
        m.extend(b)
        if driver=="rpm":
            start=rpmpackages.boundaries(b)[2]
            assert b[start:].startswith(b"\x1f\x8b")
            positions[where+start]=("gzip",b[start:])
    m.extend(b"E"*73)
    tail=len(m)
    m.extend(pgpages.page(19,checks=True)[:-1])
    return bytes(m),positions,tail


def images(driver,files,*,delete=False):
    if driver=="xfs":
        return xfs_files(files)[0]
    if driver=="squashfs":
        return streams.squashfs.make(files,alias=False,block=65536)
    with TemporaryDirectory() as d:
        root=Path(d)
        volume=root/"fs"
        with volume.open("xb") as f:f.truncate(64<<20)
        if driver=="ext4":
            tool("mkfs.ext4","-Fq","-b",4096,volume)
        else:
            assert driver=="ntfs"
            tool("mkntfs","-Q","-F","-s",512,"-c",4096,volume)
        for k,raw in files.items():
            src=root/k
            src.write_bytes(raw)
            if driver=="ext4":
                tool("debugfs","-w","-R",f"write {src} /{k}",volume)
                check=root/(k+".copy")
                tool("debugfs","-R",f"dump /{k} {check}",volume)
                assert check.read_bytes()==raw
                if delete:
                    tool("debugfs","-w","-R",f"rm /{k}",volume)
            else:
                tool("ntfscp",volume,src,"/"+k)
                assert tool("ntfscat",volume,"/"+k)==raw
        return volume.read_bytes()


def signature(items):
    return [(x["driver"],x["region"],x["grade"],x["readable"],x["codec"],x.get("format_header"))
            for x in items]



def body_proof(exe,b,expected,tail,formats):
    pos=next(i for i,(t,_) in expected.items() if t=="rpm")
    pack=expected[pos][1]
    inner=rpmpackages.boundaries(pack)[2]+pos
    gap=inner+47
    digest_inner=digest(expected[inner][1])
    baseline=None
    for width in (97,65536):
        s,c,r=trial(exe,b,formats,"--window",width)
        assert len(c)==25 and len(r)==24 and s["written"]==sum(len(v) for _,v in expected.values())
        assert len(set(x["sha256"] for x in r))==23
        records={x["candidate_id"]:x for x in r}
        left=expected.copy()
        for x in c:
            at=x["region"]["offset"]
            if at==tail:
                assert x["driver"]=="pgheap" and x["grade"]=="unverified" and x["id"] not in records
                continue
            kind,p=left.pop(at)
            assert x["driver"]==kind and x["region"]["length"]==len(p)
            assert x["grade"] in ("verified","structured")
            assert records[x["id"]]["sha256"]==digest(p)
        assert not left
        assert Counter(x["grade"] for x in c)==dict(verified=11,structured=13,unverified=1)
        if baseline is None:baseline=signature(c)
        else:assert baseline==signature(c)
    s,c,r=trial(exe,b,formats,"--outer-only")
    assert signature(c)==baseline and len(r)==23 and s["nested_report_only"]==1
    inside=streams.one(x for x in c if x.get("contained_by"))
    parent=streams.one(x for x in c if x["id"]==inside["contained_by"])
    assert inside["region"]["offset"]==inner and parent["region"]["offset"]==pos
    assert s["nested_bytes_not_written"]==len(expected[inner][1])
    assert not any(y["sha256"]==digest_inner for y in r)
    _,_,r=trial(exe,b,formats,"--outer-only","--match-sha256",digest_inner)
    assert streams.one(r)["sha256"]==digest_inner
    _,c,r=trial(exe,b,formats,"--allow-partial","--gap",f"{gap}:11")
    assert len(c)==25 and len(r)==22
    assert {x["region"]["offset"] for x in c if x["grade"]=="unverified"}=={pos,inner,tail}
    assert sorted(v["sha256"] for v in r)==sorted(digest(p) for i,(_,p) in expected.items() if i not in (pos,inner))
    print("FC10a raw",len(formats),"drivers",len(b),"bytes 24 individual objects, 23 outer, 22 with gap",flush=True)
    return baseline,signature(c),pos,inner,gap


def pieces(b,receipts,gap):
    at=0
    for row in receipts:
        if at==gap:at+=11
        n=row["logical"]["length"]
        assert row["logical"]["offset"]==at and n>0
        assert row["sha256"]==digest(b[at:at+n]) and not (at<=gap<at+n)
        at+=n
    assert at==len(b)


def check(exe):
    b,expected,tail=corpus()
    formats=sorted({t for t,p in expected.values()})
    full,broken,pos,inner,gap=body_proof(exe,b,expected,tail,formats)
    for driver,live in (("ext4",True),("ext4",False),("ntfs",True),("xfs",True),("squashfs",True)):
        disk=images(driver,{"pack":b},delete=not live)
        def run(*flags):
            return streams.exercise(exe,disk,driver,*flags,formats=formats,live=live)
        s,c,r=run()
        target=streams.one(c)
        assert s["streams_checked"]==1 and s["stream_records"]==len(full)
        assert streams.one(r)["sha256"]==digest(b) and s["written"]==len(b)
        assert signature(target["stream_check"]["records"])==full
        assert target["file"]["status"]==("live" if live else "deleted")
        if driver=="ext4":
            assert any(x["state"]=="known_zero" for x in target["content"])
        if driver=="squashfs":
            assert any(x["state"]=="decoded" for x in target["content"])
        print("FC10a",driver,live,"complete",len(full),"observations and one file",flush=True)
        for opts in (["--match-sha256",digest(expected[inner][1])],["--directory","other"]):
            s,c,r=run(*opts)
            assert not r and not s.get("streams_checked") and not any(x.get("stream_check") for x in c)
        if driver!="squashfs":
            raw=expected[pos][1]
            assert disk.count(raw)==1
            where=disk.index(raw)+gap-pos
            flags=("--gap",f"{where}:11")
            s,c,r=run(*flags)
            assert not r and not s.get("streams_checked") and not any(x.get("stream_check") for x in c)
            s,c,r=run(*flags,"--allow-partial")
            item=streams.one(c)
            assert item["grade"]=="partial" and s["written"]==len(b)-11
            chk=item["stream_check"]
            assert chk["gaps"]==[dict(offset=gap,length=11)] and signature(chk["records"])==broken
            pieces(b,r,gap)
            print("FC10a",driver,live,len(r),"physical pieces, matched logical gap and observations",flush=True)
        del disk


def shared_ranges(exe):
    b,items,tail=corpus()
    kinds=sorted({driver for driver,_ in items.values()})
    disk,loc,free=xfs_files({"stored":b},need=(len(b)+8192)//4096)
    start=loc["stored"]
    free+=73
    assert not any(disk[free:free+len(b)])
    disk[free:free+len(b)]=b
    full_page=pgpages.page(19,checks=True)
    assert b[tail:]==full_page[:-1] and len(b)%4096
    # A physical byte completing the page is outside file EOF in both
    # copies. Only the unallocated copy can be separately delivered.
    disk[start+len(b)]=disk[free+len(b)]=full_page[-1]
    items[tail]=("pgheap",full_page)
    nested=next(o for o,(t,body) in items.items() if t=="rpm")
    inner=nested+rpmpackages.boundaries(items[nested][1])[2]
    for missing in (False,True):
        extra=["--gap",f"{free+len(b)}:1"] if missing else []
        s,c,r=trial(exe,disk,["xfs",*kinds],"--include-live","--outer-only","--free-carves-only",
                    *streams.flags(*kinds),*extra)
        file=streams.one(x for x in c if x.get("file"))
        raw=[x for x in c if not x.get("file")]
        assert len(raw)==2*len(items)==50
        assert s["streams_checked"]==1 and s["nested_report_only"]==1
        by_id={x["candidate_id"]:x["sha256"] for x in r}
        assert by_id.pop(file["id"])==digest(b)
        logical=streams.one(x for x in file["stream_check"]["records"] if x["region"]["offset"]==tail)
        assert logical["grade"]=="unverified" and logical["region"]["length"]<8192
        seen=set()
        for x in raw:
            at=x["region"]["offset"]
            base=free if at>=free else start
            rel=at-base
            assert (base,rel) not in seen and rel in items
            seen.add((base,rel))
            kind,origin=items[rel]
            assert x["driver"]==kind
            assert x["carve_space"]["state"]==("used" if base==start else "free")
            if base==free and rel==tail and missing:
                assert x["grade"]=="unverified" and x["id"] not in by_id
                continue
            assert x["grade"] in ("structured","verified") and x["region"]["length"]==len(origin)
            if base==start:
                assert x["disposition"]=="withheld" and x["id"] not in by_id
            elif rel==inner:
                assert x.get("contained_by") and x["id"] not in by_id
            else:
                assert by_id.pop(x["id"])==digest(origin)
        assert not by_id and len(r)==25-int(missing)
        expected=len(b)+sum(len(body) for i,(_,body) in items.items() if i!=inner and not (i==tail and missing))
        assert s["written"]==expected
        print("FC10a XFS shared scopes, gap after EOF",missing,len(r),"deliveries",expected,"bytes",flush=True)


if __name__=="__main__":
    assert os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0 and __debug__
    check(Path(sys.argv[1]).resolve())
    shared_ranges(Path(sys.argv[1]).resolve())

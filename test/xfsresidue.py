"""An unlinked XFS inode with a surviving extent map but no trusted EOF."""
import os
import sys
import tempfile
from pathlib import Path
import struct

from extmeta import crc
from xfsdevices import create, listing, originals, require_lab, spec, trial, write_at

RAW = ("--method","residue")
TRIM = ("--method","residue-trim")
PARTS = ("--allow-partial",)


def fragments(exe,root,mode):
    files = originals("clean")
    r,b = trial(exe,root,spec(root,None),*mode,*PARTS)
    assert len(b)==len(r["candidates"])==len(files)==50
    contents = {}
    objects = {}
    by_id = {c["id"]:c for c in r["candidates"]}
    expected = {}
    for key,body in files.items():
        value = body.ljust((len(body)+4095)//4096*4096,b"\0") if mode==RAW else body.rstrip(b"\0")
        assert value and value not in expected
        expected[value] = key
    for rec,body in zip(r["receipts"],b,strict=True):
        assert body in expected,(mode,len(body))
        key = expected.pop(body)
        c = by_id[rec["candidate_id"]]
        assert c["grade"]=="partial" and c["disposition"]=="fragments"
        assert rec["logical"]["offset"]==0 and rec["file"].endswith(".part")
        f = c["file"]
        assert f["fragment"]==dict(offset=0,length=len(body))
        assert f["status"]=="historical" and not f.get("links")
        assert any(v["check"]=="XFS inode residue" and v["result"]=="unverified" for v in c["evidence"])
        assert any(v["check"]=="fragment length" and v["result"]=="estimated"
                   for v in c["evidence"])==(mode==TRIM)
        contents[key] = body
        objects[key] = c
    assert not expected
    print("XF04",mode[1],"partial",len(b),"bytes",sum(map(len,b)),flush=True)
    return contents,objects


def compare(exe,root):
    files = originals("clean")
    raw,by_name = fragments(exe,root,RAW)
    trimmed,items = fragments(exe,root,TRIM)
    exact = sorted(name for name in files if trimmed[name]==files[name])
    assert all(raw[k][:len(files[k])]==files[k] for k in files)
    assert list(sorted(set(files)-set(exact)))==["d/f24"]
    assert len(raw["d/f24"])==49152 and len(trimmed["d/f24"])==48071
    assert len(files["d/f24"])==48072 and files["d/f24"][-1]==0
    assert all(by_name[k]["id"]!=items[k]["id"] for k in files)
    print("XF05 raw covers",sum(map(len,files.values())),"known bytes, left unscored",
          sum(map(len,raw.values()))-sum(map(len,files.values())),
          "trim matched",len(exact),"final original zero retained only in raw",flush=True)
    return exact,by_name


def malformed(exe,root,items):
    candidate = items["d/f1"]
    no = int(candidate["file"]["key"]["object"])
    path = root/"image"
    with path.open("rb") as f:
        sb = f.read(512)
        group,relative = divmod(no,1<<(sb[123]+sb[124]))
        pos = group*int.from_bytes(sb[84:88],"big")*4096+relative*512
        f.seek(pos)
        inode = f.read(512)
    assert int.from_bytes(inode[152:160],"big")==no
    for mode in ("crc","unwritten","occupied","outside","crossed","not-zero","stale-tail"):
        bad = bytearray(inode)
        if mode=="unwritten":
            bad[176] |= 128
        if mode=="occupied":
            struct.pack_into(">Q",bad,184,((pos//4096)<<21)|1)
        if mode=="outside":
            struct.pack_into(">Q",bad,184,0xffffffffffffffff)
        if mode=="crossed":
            bad[192:208] = bad[176:192]
        if mode=="not-zero":
            bad[63] = 1
        if mode=="stale-tail":
            bad[-1] = 1
        bad[100:104] = bytes(4)
        if mode!="crc":
            struct.pack_into("<I",bad,100,crc(bad)^0xffffffff)
        write_at(path,pos,bad)
        report = listing(exe,root,spec(root,None),*RAW)
        assert len(report["candidates"])==49,mode
        assert all(c["file"]["key"]["object"]!=str(no) for c in report["candidates"])
        write_at(path,pos,inode)
    print("XF04 seven invalid inode or allocation cases excluded only the affected object",flush=True)


def main(exe):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        create(root,"clean")
        _,items = compare(exe,root)
        malformed(exe,root,items)
        neg = spec(root,None)
        listing(exe,root,neg,*RAW,*TRIM,invalid=True)
        assert not listing(exe,root,neg).get("candidates")
        assert not listing(exe,root,spec(root),*RAW).get("candidates")
        doc = listing(exe,root,spec(root),*RAW,"--method","standard")
        assert len(doc["candidates"])==50 and all(not c["file"].get("fragment") for c in doc["candidates"])
        for args in [(),("--allow-partial","--directory","d")]:
            r,b = trial(exe,root,neg,*TRIM,*args)
            assert not b and not r["summary"]["delivered"]
        first = items["d/f1"]
        at = first["file"]["runs"][0]["physical"]
        r = listing(exe,root,neg,*TRIM,"--gap",f"{at+3064}:17")
        x, = [c for c in r["candidates"] if c["file"]["key"]["object"]==first["file"]["key"]["object"]]
        assert x["file"]["size"]==4096
        assert any(e["check"]=="fragment length" and e["result"]=="unknown" for e in x["evidence"])
        print("XF04 role, method, grant and missing tail controls passed",flush=True)


if __name__=="__main__":
    require_lab()
    main(Path(sys.argv[1]).resolve())

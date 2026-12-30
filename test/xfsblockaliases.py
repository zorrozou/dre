"""XF07d. A still allocated block directory contains only a newer view."""
import argparse
from pathlib import Path

from xfsaliases import PAYLOADS, check, check_report, path_hint, saved, scope
from xfsdevices import retained_case, require_lab, seal_xlog, trial, write_at
from xfssearch import log_extent
from xfsrefcount import read_at


def operations(buf):
    # Fixture log records contain a single transaction. The sector
    # padding can still contain an older, internally consistent header.
    assert len(buf) >= 524 and buf[:4] == bytes.fromhex("feedbabe")
    n = int.from_bytes(buf[40:44], "big")
    assert 0 < n <= (len(buf)-512)//12
    pos = 512
    tx = buf[pos:pos+4]
    out = []
    for _ in range(n):
        assert pos+12 <= len(buf) and buf[pos:pos+4] == tx and buf[pos+8] == 0x69
        size = int.from_bytes(buf[pos+4:pos+8], "big")
        start = pos+12
        pos = start+size
        assert pos <= len(buf)
        out.append((start, pos))
    return out


def record(image,order,*,block=4096):
    # The test writer used a first-cycle internal log with 512 byte sectors.
    assert order>>32==1
    region=log_extent(image,expected_block=block)
    at=region["offset"]+(order&0xffffffff)*512
    with image.open("rb") as f:
        f.seek(at)
        h=f.read(512)
        assert h[:4]==bytes.fromhex("feedbabe") and int.from_bytes(h[16:24],"big")==order
        n=int.from_bytes(h[12:16],"big")
        assert 0<n<=32768 and n%512==0 and at+512+n<=region["offset"]+region["length"]
        body=h+f.read(n)
    assert len(body)==512+n
    def word(off):
        if off%512<4:
            return 44+4*(off//512-1)+off%512
        return off
    unfolded=bytearray(body)
    for p in range(512,len(body),512):
        for i in range(p,p+4):
            unfolded[i]=body[word(i)]
    # Retain the entire raw record for checksum repair and restoration.
    # Expose only declared operations to the fault location searches.
    end = operations(unfolded)[-1][1]
    return at,body,unfolded[:end],word


def dependencies(image,ids,got):
    # The intact file and a documented split commit must both be present
    # before a conflict is introduced. Never infer the expected result
    # from the outcome of that conflict.
    dependent=set()
    for key,rule in (("raw","separate directory entries"),("replace","same-commit replacement")):
        notes=[e for e in got[key]["evidence"] if e["check"]=="XFS linked versions"]
        if not notes:continue
        note,=notes
        assert note["result"]=="corroborated"
        slot=read_at(image,ids[key]*512,512)
        assert slot[:2]==b"IN" and int.from_bytes(slot[152:160],"big")==ids[key]
        if "physical extent residue agrees" in note["reason"]:
            assert any(slot[176:192])
            continue
        assert not any(slot[176:]) and rule in note["reason"]
        dependent.add(key)
    return dependent


def faults(exe,root,doc,ids,got,*,case="ordinary"):
    dependent=dependencies(root/"image",ids,got)
    if case in ("held","last"):assert "raw" in dependent
    if case=="last":assert dependent=={"raw","replace"}
    expected=set(PAYLOADS)-dependent
    image=root/"image"
    mark,=[l["name_change"] for l in got["raw"]["file"]["links"] if l["path"]=="d/plain"]
    at,body,unfolded,word=record(image,int(mark["observed"]))
    start=unfolded.index(b"XDB3",512)
    name=unfolded.index(b"plain",start)
    assert unfolded[name-1]==5 and int.from_bytes(unfolded[name-9:name-1],"big")==ids["raw"]
    # 8-byte inode, length, "plain", file type, alignment, 2-byte tag.
    # The page may have been recorded as disjoint 128-byte regions.
    tag=name-9+24-2
    offset=int.from_bytes(unfolded[tag:tag+2],"big")
    assert offset%8==0 and 96<=offset<4096-24
    seal=seal_xlog(body)
    offsets=[start+i for i in (3,15,39,47,71,87)]+[name,tag+1]
    for off in offsets:
        raw=bytearray(body)
        raw[word(off)]^=1
        seal(raw)
        try:
            write_at(image,at,raw)
            report,b=trial(exe,root,doc,"--include-live")
            assert sorted(b)==sorted(PAYLOADS[k] for k in expected),(off,case,dependent)
            seen={c["id"]:c for c in report["candidates"]}
            assert len(report["candidates"])==len(expected)
            assert set(seen)=={got[k]["id"] for k in expected}
            for key in expected:
                c=got[key]
                candidate=seen[c["id"]]
                assert candidate["content"]==c["content"]
                links=candidate["file"]["links"]
                if key!="raw":
                    assert links==c["file"]["links"]
                    continue
                hint,=links
                assert path_hint(hint)=="d/raw-ff" and not hint["proven"]
                assert "name_change" not in hint and hint["visibility"]=="deleted"
        finally:
            write_at(image,at,body)
    r,b=trial(exe,root,doc,"--include-live")
    assert check_report(r,b,ids,PAYLOADS,padded=True)==got
    print("XF07d withheld",case,len(offsets),len(dependent),len(offsets)*len(expected),len(b),flush=True)


if __name__=="__main__":
    require_lab()
    parser=argparse.ArgumentParser()
    parser.add_argument("exe",type=Path)
    parser.add_argument("--previous",type=Path)
    parser.add_argument("--tools",type=Path)
    a=parser.parse_args()
    exe=a.exe.resolve(strict=True)
    for mode in ("xaliasblock","xaliasblock1k","xaliasblock4k"):
        with retained_case(mode) as t:
            root=Path(t)
            doc,ids,got=check(exe,root,mode,a.previous,a.tools,padded=True)
            if mode=="xaliasblock":
                scope(exe,root,doc,ids,padded=True,tag="XF07d")
                saved(exe,root,doc,ids,padded=True,tag="XF07d")
                faults(exe,root,doc,ids,got)

    if not a.previous:
        # Cover both dependencies explicitly even if the scheduler
        # coalesced the unlink, clear and retirement in the first case.
        for case in ("held","last"):
            mode="xaliasblock"+case
            with retained_case(mode) as root:
                doc,ids,got=check(exe,root,mode,None,None,padded=True)
                faults(exe,root,doc,ids,got,case=case)

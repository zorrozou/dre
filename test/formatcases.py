"""Raw-carving checks using precomputed origins, sizes, grades and original bytes."""
from pathlib import Path
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import baseline, packed, trial


def score(exe, codec, items, grades, legacy=None):
    assert sorted(items)==sorted(grades) and items
    assert len(set(map(digest,items.values())))==len(items)
    def compare(data,positions,*flags):
        s, c, r = trial(exe,data,[codec],*flags)
        assert len(r)==len(positions), (len(positions),len(r),
            [(v["grade"],v["region"],v["evidence"][-1]) for v in c if v["disposition"]=="withheld"][:5])
        records = {x["id"]:x for x in c}
        expected = positions.copy()
        for receipt in r:
            target = records[receipt["candidate_id"]]
            name = expected.pop(target["region"]["offset"])
            assert target["driver"]==codec and target["provenance"]=="unknown"
            assert target["grade"]==grades[name],(name,target)
            assert target["region"]["length"]==len(items[name])
            assert digest(items[name])==receipt["sha256"],name
        assert not expected and s["written"]==sum(map(len,items.values()))
    for aligned in (True,False):
        compare(*packed(items,aligned))
    joined,starts=bytearray(),{}
    for name,raw in items.items():
        starts[len(joined)]=name
        joined.extend(raw)
    compare(bytes(joined),starts,"--window",8192)
    print("FC04",codec,len(items),"originals",len(joined),"bytes, aligned, shifted and adjacent,",
          sum(g=="verified" for g in grades.values()),"verified",flush=True)
    if legacy:
        with TemporaryDirectory() as tmp:
            baseline(exe,items,legacy,Path(tmp)/codec,[codec],"FC04-"+codec)


def no_export(exe,codec,raw,*flags,grade=None):
    _,c,r = trial(exe,raw,[codec],"--allow-partial",*flags)
    assert not r,(codec,len(raw),flags,r[:1])
    if grade:
        starts = [x for x in c if x["region"]["offset"]==0]
        assert len(starts)==1 and starts[0]["grade"]==grade,(flags,grade,starts)


def seam(exe,codec,raw,header,expanded=None):
    # Hit the first byte of the signature before a 4 MiB checkpoint.
    offset=(4<<20)-header+1
    _,c,r=trial(exe,b"-"*offset+raw+b"+",[codec],"--gap",f"{offset+len(raw)}:1")
    x,=[x for x in c if x["region"]["offset"]==offset]
    assert x["region"]["length"]==len(raw) and r[0]["sha256"]==digest(raw)
    no_export(exe,codec,raw,"--read",f"1:{len(raw)-1}")
    no_export(exe,codec,raw,"--directory","missing")
    no_export(exe,codec,raw,"--max-record",len(raw)-1)
    no_export(exe,codec,raw,"--gap",f"{len(raw)-2}:1")
    if expanded:
        no_export(exe,codec,raw,"--max-expanded",expanded-1,grade="unverified")
    for cut in (1,2,5,9):
        no_export(exe,codec,raw[:-cut])
    limits=["--max-record",len(raw)]
    if expanded:
        limits+=["--max-expanded",expanded]
    _,_,r=trial(exe,raw+b"ignored suffix",[codec],*limits)
    assert len(r)==1 and r[0]["sha256"]==digest(raw)
    print("FC04",codec,"truncations, limits, filters, gap and seam",flush=True)

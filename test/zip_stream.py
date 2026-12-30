"""FC03f. Exact streamed ZIP records with a missing central directory."""
from hashlib import shake_256
import os
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial
from preview import Pair
from xfsdevices import require_lab
from zip_entry import ARGS,RULES,outcomes,pieces,restart,samples
from ziparchives import archive,no_signature


def source():
    # Put markers and a length close to a real decoder window in the data.
    rows = [("word/document.xml",b"<doc>page</doc>"*3400,8),
            ("../report.bin",shake_256(b"stream").digest(32779),8),
            ("duplicate",b"PK\x03\x04PK\x07\x08"*91,8),
            ("duplicate",b"\0"*999,8)]
    cases = []
    for wide in (False,True):
        for signed in (False,True):
            for row in rows:
                complete = archive([row],stream=True,force=wide)
                if not signed:
                    complete = no_signature(complete)
                b, = pieces(complete,[row])
                assert b[6]&8
                width = (20 if wide else 12)+(4 if signed else 0)
                data = 30+sum(struct.unpack_from("<HH",b,26))
                assert struct.unpack_from("<QQ" if wide else "<II",b,len(b)-width+(8 if signed else 4))==(len(b)-width-data,len(row[1]))
                cases.append((b,width,data,len(row[1])))
    return cases


def upgrade(exe,prior,raw,answer):
    row = samples()[1]
    last, = pieces(archive([row]),[row])
    old = {len(raw):last}
    new = {**answer,**old}
    with TemporaryDirectory() as tmp:
        job = Pair(exe,Path(tmp),raw+last)
        versions = [(prior,old),(exe,new)]
        saved = {}
        for tool,truth in versions:
            job.exe = tool
            p = job.plan(*ARGS,"--report-only","--save-index")
            r = job.run(p)
            assert len(r["candidates"])==len(truth)
            saved[tool] = p,r["summary"]["index_id"]
        assert saved[prior][0]["id"]!=saved[exe][0]["id"] and saved[prior][1]!=saved[exe][1]
        for tool,other in ((prior,exe),(exe,prior)):
            job.exe = tool
            p,key = saved[other]
            job.run(p,"resume",fail=True)
            job.run(job.plan(*ARGS,"--from-index",key),fail=True)
            assert not list(job.target.iterdir())
        for tool,truth in versions:
            job.exe = tool
            _,key = saved[tool]
            r = job.run(job.plan(*ARGS,"--from-index",key))
            assert r["summary"]["reused_index"]==key
            outcomes(r["candidates"],r["receipts"],truth)
    print("FC03f upgrade",len(old),len(new),4,flush=True)


def measure(exe,prior,cases):
    image = bytearray(b"!"*4095)
    answer = {}
    for b,width,data,length in cases:
        answer[len(image)] = b
        image.extend(b)
    raw = bytes(image)
    if prior:
        assert not trial(prior,raw,RULES)[2]
        print("FC03f prior",0,0,flush=True)
        upgrade(exe,prior,raw,answer)
    assert not trial(exe,raw,["zip"])[2]
    for window in (31,4096,1048576):
        total,cs,rs = trial(exe,raw,RULES,"--window",window)
        assert len(cs)==len(answer) and total["written"]==len(raw)-4095
        outcomes(cs,rs,answer)
    chosen = sorted(answer)[-2]
    _,cs,rs = trial(exe,raw,RULES,"--match-sha256",digest(answer[chosen]))
    # The digest is of the original record, including the descriptor.
    outcomes(cs,rs,{chosen:answer[chosen]})
    print("FC03f recovered",len(answer),sum(map(len,answer.values())),sum(x[3] for x in cases),3,len(answer[chosen]),flush=True)


def controls(exe,cases):
    bad,kept = 0,0
    for b,width,data,length in cases[::4]:
        next_record = cases[5][0]
        for pos in [4,6,14,18,22,data+2,len(b)-width,len(b)-width//2,len(b)-1]:
            fault = bytearray(b)
            fault[pos] ^= 1 if pos!=4 else 128
            _,cs,rs = trial(exe,bytes(fault)+next_record,RULES,"--allow-partial")
            outcomes(cs,rs,{len(b):next_record})
            bad += 1
        for pos in [data+1,len(b)-width,len(b)-1,len(b)]:
            _,cs,rs = trial(exe,b+b"!",RULES,"--gap",f"{pos}:1","--allow-partial")
            outcomes(cs,rs,{0:b} if pos==len(b) else {})
            kept += int(pos==len(b))
        _,cs,rs = trial(exe,b+b"!",RULES,"--max-record",len(b),"--max-expanded",length)
        outcomes(cs,rs,{0:b})
        for opts in [["--max-record",len(b)-1],["--max-expanded",length-1],["--read",f"0:{len(b)-1}"]]:
            assert not trial(exe,b,RULES,"--allow-partial",*opts)[2]
        # The original intact archive and local result may coexist.
        stream = archive(samples(),stream=True,force=width>=20)
        _,_,rs = trial(exe,stream,["zip","zip-entry"],"--outer-only")
        assert [r["sha256"] for r in rs]==[digest(stream)]
    rows = [("empty",b"",8),("stored",b"a"*512,0),("other",b"b"*126,12)]
    for wide in (True,False):
        raw = b"".join(pieces(archive(rows,stream=True,force=wide),rows))
        assert not trial(exe,raw,RULES,"--allow-partial")[2]
    print("FC03f controls",bad,16,kept,12,6,flush=True)


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    cases = source()
    measure(exe,prior,cases)
    controls(exe,cases)
    if os.getenv("DRE_RESTART_TEST"):
        restart(exe,[x[0] for x in cases],"FC03f")

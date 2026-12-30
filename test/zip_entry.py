"""FC03e. Recover CRC-checked payload records after losing the ZIP directory."""
from hashlib import shake_256
from io import BytesIO
from pathlib import Path
import os
import struct
import sys
from tempfile import TemporaryDirectory
import zipfile

from acceptance import digest
from binary import trial
from preview import Pair
from restart import snapshot
from xfsdevices import require_lab
from ziparchives import archive

RULES = ["zip-entry"]
ARGS = ("--driver","zip-entry")


def pieces(raw,inputs):
    # Use the intact central directory as the independent answer, then
    # withhold it from the source passed to the recovery program.
    with zipfile.ZipFile(BytesIO(raw)) as reader:
        expected = []
        info = reader.infolist()
        assert len(info)==len(inputs)
        for i,(f,(_,data,method)) in enumerate(zip(info,inputs,strict=True)):
            assert reader.read(f)==data and f.compress_type==method
            end = info[i+1].header_offset if i+1<len(info) else reader.start_dir
            record = raw[f.header_offset:end]
            assert record.startswith(b"PK\x03\x04")
            expected.append(record)
        assert b"".join(expected)==raw[:reader.start_dir]
        return expected


def outcomes(candidates,receipts,answer):
    by_id = {c["id"]:c for c in candidates}
    assert len(by_id)==len(candidates)
    actual = {}
    for r in receipts:
        c = by_id[r["candidate_id"]]
        pos = c["region"]["offset"]
        assert pos not in actual and pos in answer and c["region"]["length"]==len(answer[pos])
        assert c["driver"]==c["codec"]=="zip-entry" and c["grade"]=="verified"
        assert c["provenance"]=="unknown" and c["version"]=="unknown"
        assert any("names unverified" in f["reason"] for f in c["evidence"])
        assert r["verified"] and r["sha256"]==digest(answer[pos])
        assert r["file"]==Path(r["file"]).name and not any(s in r["file"] for s in ("report","secret","xml"))
        actual[pos] = c["id"]
    assert set(actual)==set(answer),(sorted(actual),sorted(answer))
    return actual


def samples():
    rows = [("word/document.xml",b"<doc>sample</doc>"*54,8),
            ("xl/worksheets/sheet1.xml",b"<sheet>row</sheet>"*300,0),
            ("../secret.txt",shake_256(b"source").digest(777),8),
            ("report.bin",b"\0"*4096,8),("report.bin",b"\xff"*541,0),
            ("报告.bin",shake_256(b"draft").digest(37011),0)]
    return rows


def missing(exe,prior):
    rows = samples()
    image = bytearray(b"!"*4093)
    answer = {}
    for force in (False,True):
        whole = archive(rows,force=force)
        records = pieces(whole,rows)
        for part in records:
            answer[len(image)] = part
            image.extend(part)
        image.extend(b"\0"*151)
    raw = bytes(image)
    if prior:
        assert not trial(prior,raw,["zip"])[2]
        print("FC03e prior",0,0,flush=True)
    for names in ([],["zip"]):
        assert not trial(exe,raw,names)[2]
    for window in (7,4096,1048576):
        total,candidates,receipts = trial(exe,raw,RULES,"--window",window)
        assert len(candidates)==len(answer) and total["written"]==sum(map(len,answer.values()))
        outcomes(candidates,receipts,answer)
    selected = min(answer)
    pos = selected+len(answer[selected])//2
    rest = {k:v for k,v in answer.items() if k!=selected}
    for opts in ([],["--allow-partial"]):
        _,cs,rs = trial(exe,raw,RULES,"--gap",f"{pos}:1",*opts)
        outcomes(cs,rs,rest)
        _,cs,rs = trial(exe,raw,RULES,"--gap",f"{selected+len(answer[selected])-2}:1",*opts)
        outcomes(cs,rs,rest)
    _,cs,rs = trial(exe,raw,RULES,"--match-sha256",digest(answer[selected]))
    outcomes(cs,rs,{selected:answer[selected]})
    assert not trial(exe,raw,RULES,"--directory","word","--allow-partial")[2]
    print("FC03e entries",len(answer),sum(map(len,answer.values())),2*sum(len(row[1]) for row in rows),3,4,flush=True)
    with TemporaryDirectory() as tmp:
        job = Pair(exe,Path(tmp),raw)
        p = job.plan(*ARGS,"--report-only","--save-index")
        r = job.run(p)
        key = r["summary"]["index_id"]
        ids = [c["id"] for c in r["candidates"] if c["region"]["offset"]==selected]
        assert len(ids)==1 and not r.get("receipts")
        q = job.plan(*ARGS,"--from-index",key,"--candidate",ids[0])
        delivered = job.run(q)
        assert delivered["summary"]["reused_index"]==key
        outcomes(delivered["candidates"],delivered["receipts"],{selected:answer[selected]})
        out = job.target/("job-"+q["id"])
        f, = list(out.iterdir())
        assert f.read_bytes()==answer[selected] and not f.is_symlink()
        saved = snapshot(out)
        job.run(q,"resume")
        assert saved==snapshot(out)
        job.run(job.plan("--driver","zip","--from-index",key),fail=True)
    print("FC03e index",len(answer),len(ids),len(answer[selected]),flush=True)


def controls(exe):
    rows = samples()[:3]
    whole = archive(rows)
    records = pieces(whole,rows)
    for names in (["zip"],["zip","zip-entry"]):
        flags = ["--outer-only"] if len(names)>1 else []
        _,_,rs = trial(exe,whole,names,*flags)
        assert [r["sha256"] for r in rs]==[digest(whole)]
    _,_,rs = trial(exe,whole,["zip","zip-entry"])
    assert sorted(r["sha256"] for r in rs)==sorted(digest(b) for b in [whole,*records])
    # Damage the local payload or a checked size but preserve subsequent records.
    count = 0
    for force in (False,True):
        parts = pieces(archive(rows,force=force),rows)
        for i in (0,1):
            first = parts[i]
            next_record = parts[2]
            name,extra = struct.unpack_from("<HH",first,26)
            for pos in (0,4,6,8,14,18,22,26,28,30+name+extra+2):
                corrupt = bytearray(first)
                corrupt[pos] ^= 128
                _,cs,rs = trial(exe,bytes(corrupt)+next_record,RULES,"--allow-partial")
                outcomes(cs,rs,{len(first):next_record})
                count += 1
            for limits in (["--max-record",len(first)-1],["--max-expanded",len(rows[i][1])-1],
                           ["--read",f"1:{len(first)-1}"],["--read",f"0:{len(first)-1}"]):
                assert not trial(exe,first,RULES,*limits,"--allow-partial")[2]
    examples = [("empty",b"",0),("blank",b"",8),("unsupported",b"sample",12)]
    for item in examples:
        part, = pieces(archive([item]),[item])
        assert not trial(exe,part,RULES,"--allow-partial")[2]
    print("FC03e controls",count,16,len(examples),3,flush=True)


def restart(exe,records,tag):
    from restart import Job,compare
    worker = Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True)
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        data = root/"input"
        image = bytearray(b"!"*((4<<20)-2))
        answer = {}
        # Stop after the second 32-hit checkpoint, leaving at least one candidate.
        for _ in range(64//len(records)+1):
            for member in records:
                answer[len(image)] = member
                image.extend(member)
            image.extend(b"\0"*9)
        data.write_bytes(image)
        data.chmod(0o400)
        spec = dict(members=[dict(id="data",path=str(data))],target="data")
        stages = ("direct","batch","validation-batch","validated","writing","published","receipt","index-ready")
        for stage in stages:
            job = Job(exe,worker,root/stage,spec,ARGS)
            p = job.plan("--save-index")
            if stage=="direct":
                job.call("run",p)
                base = job.report(p)
                assert base["summary"]["status"]=="completed"
            else:
                job.stop(p,stage,second=stage=="validation-batch")
            for again in range(2):
                job.call("resume",p)
                report = job.report(p)
                compare(report,base)
                outcomes(report["candidates"],report["receipts"],answer)
                assert sorted(job.files(p,report))==sorted(answer.values())
                key = report["summary"]["index_id"]
                if again:
                    assert (key,snapshot(job.output(p)))==saved
                else:
                    saved = (key,snapshot(job.output(p)))
        selected = max(answer)
        which, = [c["id"] for c in report["candidates"] if c["region"]["offset"]==selected]
        q = job.plan("--from-index",key,"--candidate",which)
        job.stop(q,"index-loaded")
        for _ in range(2):
            job.call("resume",q)
            r = job.report(q)
            assert job.files(q,r)==[answer[selected]]
            assert r["summary"]["reused_index"]==key
        assert data.read_bytes()==image
    print(tag,"restart",len(stages),2*(len(stages)+1),len(answer),sum(map(len,answer.values())),flush=True)


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    prior = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    missing(exe,prior)
    controls(exe)

    if os.getenv("DRE_RESTART_TEST"):
        rows = samples()
        restart(exe,pieces(archive(rows,force=True),rows),"FC03e")

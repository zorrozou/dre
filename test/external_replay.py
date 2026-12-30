"""Independent byte and physical proof for external journal recovery."""
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest
from extjournal import LOG, SIZE, job, manifest, truth, change_jbd
from extmeta import inode, u16, u32, crc
from extentdigest import actual
from journalring import be, put
from replay_device import pair, frames, conflicts, rotate
from replay_point import at
from restart import Job, snapshot
from xfsdevices import require_lab

METHOD = ("--method","replay-journal")
NAMES = ("alpha","brief","sparse")


def entries(bs, y, w):
    # Read only the original unwrapped fixture.
    for pos in range(w["ring_start"], w["head"]):
        p = pos*bs
        if be(y,p) != 0xc03b3998 or be(y,p+4)!=1:
            continue
        d = pos
        q = p+12
        while True:
            d += 1
            flags = be(y,q+4)
            yield p,q,be(y,q),d
            if flags & 8:
                break
            q += 16 if flags & 2 else 32


def originals(bs, x, y, w):
    files = truth()
    ids, places, points = {},{},{}
    for name in NAMES:
        no, = [k for k in range(11,32) if u32(x,inode(x,k)+4)==len(files[name])]
        ids[name] = no
        if name != "brief":
            places[name] = actual(x,no,files[name])[0]
    for p,_,target,d in entries(bs,y,w):
        for name,no in ids.items():
            at = inode(x,no)
            if at//bs != target:
                continue
            loc = d*bs + at%bs
            if u32(y,loc+100)==u32(x,at+100) and u16(y,loc+26)==0 and u32(y,loc+20):
                points.setdefault(name,be(y,p+8))
    seq = [points[k] for k in NAMES]
    assert int(w["first"])<seq[0]<seq[1]<seq[2]<=int(w["last"])
    return ids, places, [seq[0]-1,*seq]


def erase(src,bs,places):
    img = bytearray(src)
    for locations in places.values():
        for address in locations.values():
            img[address:address+bs] = b"!"*bs
    return bytes(img)


def check(r, bodies, seq, wanted, ids, journal, shift=0, direct=True):
    files = truth()
    assert sorted(bodies)==sorted(files[k] for k in wanted),(seq,wanted,list(map(len,bodies)),r["filesystems"])
    fs, = r["filesystems"]
    assert fs["status"]=="completed" and not fs.get("replay_window")
    candidates = {c["id"]:c for c in r.get("candidates") or []}
    assert len(candidates)==len(wanted)
    for receipt,body in zip(r.get("receipts") or [],bodies,strict=True):
        name, = [name for name in wanted if files[name]==body]
        assert receipt["verified"] and receipt["sha256"]==digest(body)
        c = candidates[receipt["candidate_id"]]
        assert c["version"].startswith(f"replay-at-{seq:08x}-jbd2-") and c["grade"]=="mapped"
        assert int(c["file"]["key"]["object"])==ids[name] and not c["file"].get("links")
        proof, = [e for e in c["evidence"] if e["check"]=="external journal"]
        assert proof["result"]=="bound" and "original metadata pages match one committed state" in proof["reason"]
        evidence, = [e for e in c["evidence"] if e["check"]=="ext4 read-only replay"]
        assert f"selected transaction {seq} inclusive" in evidence["reason"] and "journal payloads only" in evidence["reason"]
        at = 0
        for row in c["file"]["runs"]:
            p,n = row["offset"],row["length"]
            assert p==at and n>0
            at += n
            if row["state"]=="known_zero":
                assert name=="sparse" and body[p:p+n]==bytes(n)
                continue
            block = row["physical"]
            assert row["state"]=="data" and row["member"]=="wal"
            assert journal[block:block+n]==body[p:p+n]
        assert at==len(body)
        if name=="brief":
            assert [q["length"] for q in c["file"]["runs"]]==[60,33]
        if direct:
            for physical in c["content"]:
                if physical["state"]!="data":
                    assert name=="sparse" and physical["state"]=="known_zero"
                    continue
                assert physical["source_id"]=="log"
                p,n = physical["offset"], physical["length"]
                i = physical["physical"]-shift
                assert i>=0 and journal[i:i+n]==body[p:p+n]


def successful(exe, bs, x, y, z, w, ids, places, points):
    erased = erase(z,bs,places)
    for count,seq in enumerate(points):
        check(*job(exe,erased,y,*at(seq)),seq,NAMES[:count],ids,y)
    last = int(w["last"])
    check(*job(exe,x,y,*METHOD),last,NAMES,ids,y)
    check(*job(exe,erased,y,*METHOD),last,NAMES,ids,y)
    moved, _ = rotate(y,bs,w)
    check(*job(exe,erased,moved,*at(last),sliced=True),last,NAMES,ids,moved,27)
    for count in (0,1):
        seq = points[count]
        options = (*at(seq),"--match-sha256",digest(truth()["alpha"]))
        r,b = job(exe,erased,y,*options)
        assert b==[truth()["alpha"]]*count
    print("ET05d exact",bs,"0 1 2 3 files",sum(len(truth()[k]) for k in NAMES),"bytes at last")

def one_missing(bs, places, y, w):
    # Redirect one address without changing its payload. The log can no
    # longer vouch for these logical bytes, even if a readable home copy
    # happens to have the same numeric address as another journal page.
    where = places["alpha"][1]//bs
    p,q,_,block = next(t for t in entries(bs,y,w) if t[2]==where)
    dest = SIZE//bs-2
    assert all(t[2]!=dest for t in entries(bs,y,w))
    b = bytearray(y)
    put(b,q,dest)
    put(b,p+bs-4,0)
    put(b,p+bs-4,crc(b[p:p+bs],crc(y[1128:1144])))
    if w["ring_start"]<=where<w["ring_end"]:
        start = w["ring_start"]
        span = w["ring_end"]-start
        n = (block-where)%span
        rotated = b[:start*bs]+b[(start+n)*bs:]+b[start*bs:(start+n)*bs]
        h = (start-1)*bs
        first = start+(-n)%span
        b = change_jbd(change_jbd(rotated,h,28,first),h,88,first)
        assert b[where*bs:(where+1)*bs]==truth()["alpha"][bs:2*bs]
    else:
        assert bs==1024
    return bytes(b)


def partial(exe,bs,z,y,w,ids,places):
    img = erase(z,bs,places)
    log = one_missing(bs,places,y,w)
    target = truth()["alpha"]
    flags = (*METHOD,"--object",str(ids["alpha"]))
    r,b = job(exe,img,log,*flags)
    assert not b
    c, = r["candidates"]
    assert c["readable"]==len(target)-bs
    missed, = [q for q in c["file"]["runs"] if q["state"]=="missing"]
    assert missed["offset"]==missed["length"]==bs and not missed.get("member") and not missed.get("physical")
    r,b = job(exe,img,log,*flags,"--allow-partial")
    parts = []
    for rec,chunk in zip(r["receipts"],b,strict=True):
        pos,n = rec["logical"]["offset"],rec["logical"]["length"]
        assert pos+n<=bs or pos>=2*bs
        assert rec["verified"] and chunk==target[pos:pos+n]
        parts.append((pos,n))
    cursor = 0
    for p,n in sorted(parts):
        if cursor==bs:
            cursor += bs
        assert p==cursor
        cursor += n
    assert cursor==len(target)
    r,b = job(exe,img,log,*flags,"--allow-partial","--match-sha256",digest(target))
    assert not b
    print("ET05d partial",bs,len(target)-bs,"bytes verified")

def boundaries(exe,old,x,z,y,w,ids,points):
    trials = conflicts(x,z,y,4096,w)
    trials.append(("foreign",x,pair(4096)[3],{}))
    for name,a,b,kw in trials:
        r,bodies = job(exe,a,b,*at(points[2]),"--allow-partial",**kw)
        assert not bodies and not r.get("candidates") and not r.get("receipts"),name
        fs, = r["filesystems"]
        assert fs["status"]=="partial" and any(q["check"]=="ext4 read-only replay" for q in fs["issues"]),(name,fs)
    for point in (int(w["first"])-1,int(w["last"])+1):
        r,bodies = job(exe,z,y,*at(point))
        assert not bodies and not r.get("candidates")
        assert "outside active window" in r["filesystems"][0]["issues"][0]["reason"]
    print("ET05d blocked",len(trials),"pairs 2 outside")
    with TemporaryDirectory() as name:
        root = Path(name).resolve()
        spec = manifest(root,x,y)
        j = Job(exe,None,root/"check",spec,("--driver","ext4"))
        args = ["plan","--storage",j.spec,"--work",j.work,"--output",j.out,*j.args]
        if old:
            cli(old,*args,*METHOD,fail=True)
        for method in ("replay-orphan","fast-commit","replay"):
            cli(exe,*args,"--method",method,fail=True)
        for need in ("1"*64, digest(truth()["alpha"])):
            cli(exe,*args,*METHOD,"--expect-extent-sha256",
                f"{ids['alpha']}:{u32(x,inode(x,ids['alpha'])+100)}:15099:{need}",fail=True)
        assert not snapshot(j.work) and not snapshot(j.out)
        p = j.plan(*at(points[2]),"--save-index","--list-only")
        j.call("run",p)
        key = j.report(p)["summary"]["index_id"]
        base = j.preserve(p)
        deliver = j.plan(*at(points[2]),"--from-index",key)
        if old:
            j.exe = old
            j.call("run",deliver,fail=True)
            j.exe = exe
        j.call("run",deliver)
        r = j.report(deliver)
        check(r,j.files(deliver,r),points[2],NAMES[:2],ids,y)
        for wrong in (at(points[1]), at(points[3]), METHOD):
            bad = j.plan(*wrong,"--from-index",key)
            j.call("run",bad,fail=True)
            assert not snapshot(j.output(bad))
        assert j.preserve(p)==base
        assert (root/"fs").read_bytes()==x and (root/"log").read_bytes()==y
    print("ET05d selection 5 invalid plans 3 wrong indexes 2 delivered")


def versions(exe, prior):
    from active import Origin
    from replay_point import deletions

    src = Origin(4096)
    seq = deletions(src)[2]
    for writer,reader in ((prior,exe),(exe,prior)):
        with TemporaryDirectory() as name:
            root=Path(name)
            p=root/"test"
            p.write_bytes(src.image)
            spec=dict(members=[dict(id="one",path=str(p))],views=[],target="one")
            task=Job(writer,None,root/"old",spec,("--driver","ext4"))
            plan=task.plan(*at(seq),"--list-only","--save-index")
            task.call("run",plan)
            report=task.report(plan)
            assert len(report["candidates"])==2
            key=report["summary"]["index_id"]
            saved=task.preserve(plan)
            task.exe=reader
            task.call("resume",plan,fail=True)
            task.call("run",plan,fail=True)
            other=task.plan(*at(seq),"--list-only","--save-index")
            assert plan["id"]!=other["id"]
            stale=task.plan(*at(seq),"--from-index",key)
            task.call("run",stale,fail=True)
            assert not snapshot(task.out)
            task.exe=writer
            assert saved==task.preserve(plan)
            task.exe=reader
            direct=task.plan(*at(seq))
            task.call("run",direct)
            assert sorted(task.files(direct,task.report(direct)))==sorted([src.want["stream"],src.want["escape"]])
            print("ET05 version prior plan resume index rejected fresh 2 verified")

def main(exe, old=None):
    require_lab()
    for bs in (4096,2048,1024):
        x,prior,z,y = pair(bs)
        w = frames(y,bs)
        ids,places,points = originals(bs,x,y,w)
        successful(exe,bs,x,y,z,w,ids,places,points)
        partial(exe,bs,z,y,w,ids,places)
        if bs==4096:
            boundaries(exe,old,x,z,y,w,ids,points)
    if old:
        versions(exe,old)


if __name__=="__main__":
    main(*sys.argv[1:])

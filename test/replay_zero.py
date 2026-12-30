"""Confirm each per-inode zero transition on isolated kernel journal pairs."""
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from external_replay import entries, erase, one_missing
from extjournal import job, manifest, truth
from extmeta import inode, u16, u32, crc, fix_inode, seed, put16
from extentdigest import actual
from journalring import be
from replay_device import pair, frames, rotate
from replay_point import at
from restart import Job, compare
from xfsdevices import require_lab

ORDER = ("blank","brief","alpha","sparse")
WANT = dict(truth(),blank=b"")
FULL, EMPTY = "replay-journal","replay-empty"


class Changes:
    def __init__(self,bs):
        self.bs = bs
        x,prior,z,y = pair(bs,"pending-zero-")
        self.before,self.y = x,y
        self.w = w = frames(y,bs)
        self.ids = {}
        self.places = {}
        for name in ORDER:
            number, = [i for i in range(11,32) if u32(x,inode(x,i)+4)==len(WANT[name])
                       and u16(x,inode(x,i)+26)==1]
            self.ids[name] = number
            if name in ("alpha","sparse"):
                self.places[name] = actual(x,number,WANT[name])[0]
        self.img = erase(z,bs,self.places)
        # Identify commit IDs in the source bytes, without using DRE's
        # window or any of its candidates.
        self.changes = {}
        self.pages = {k:[] for k in ORDER}
        for p,q,target,d in entries(bs,y,w):
            seq = be(y,p+8)
            for name,no in self.ids.items():
                start = inode(x,no)
                if start//bs!=target:
                    continue
                a = d*bs+start%bs
                self.pages[name].append((seq,p,q,d,a))
                assert u32(y,a+100)==u32(x,start+100)
                if name in ("brief","alpha"):
                    event = u32(y,a+4)==0 and u16(y,a+26)==1
                else:
                    event = u32(y,a+20)!=0 and u16(y,a+26)==0
                if event:
                    self.changes.setdefault(name,seq)
        self.last = int(w["last"])
        self.points = [int(frames(prior,bs)["last"]),*[self.changes[n] for n in ORDER],self.last]
        assert self.points==sorted(set(self.points)),self.points

    def skipped(self,name,seq):
        return sum(self.changes[name]<n<=seq for n,*_ in self.pages[name])


def verify(src,r,bodies,seq,method,wanted,log,*,previous=False,issues=False):
    fs, = r["filesystems"]
    assert fs["status"]==("partial" if issues else "completed"),fs
    if issues:
        assert fs["issues"] and all(q["check"]=="committed slot allocation" for q in fs["issues"])
    by_id = {c["id"]:c for c in r.get("candidates") or []}
    seen = set()
    assert len(by_id)==len(wanted)==len(bodies),(src.bs,seq,method,wanted,list(map(len,bodies)))
    for row,body in zip(r.get("receipts") or [],bodies,strict=True):
        c = by_id[row["candidate_id"]]
        obj = c["file"]
        name, = [k for k in wanted if str(src.ids[k])==obj["key"]["object"]]
        assert name not in seen
        seen.add(name)
        assert not obj.get("links")
        assert body==(b"" if method==EMPTY else WANT[name])
        assert row["verified"] and row["sha256"]==digest(body)
        assert c["version"].startswith(f"replay-at-{seq:08x}-")
        if method==EMPTY:
            assert c["version"].endswith(f"-zero-{src.changes[name]:08x}")
        if name in ("brief","alpha") or method==EMPTY:
            event, = [q for q in c["evidence"] if q["check"]=="committed length change"]
            assert event["result"]==("empty unlink" if name=="blank" else "truncated")
            assert f"transaction {src.changes[name]}," in event["reason"]
            n = src.skipped(name,seq)
            if seq>src.last:
                page = inode(src.before,src.ids[name])//src.bs
                n += sum(target==page and src.last<be(log,p+8)<=seq
                         for p,_,target,_ in entries(src.bs,log,frames(log,src.bs)))
            followed = [q for q in c["evidence"] if q["check"]=="committed slot continuity"]
            assert len(followed)==int(n>0 and not previous)
            if followed:
                assert f"in {n} later committed" in followed[0]["reason"],(name,n,followed[0])
        assert any(q["check"]=="external journal" and q["result"]=="bound" for q in c["evidence"])
        for key,data,tag in (("runs",obj,"member"),("content",c,"source_id")):
            off = 0
            for span in data.get(key) or []:
                assert span["offset"]==off and span["length"]>0
                end = off+span["length"]
                if span["state"]=="known_zero":
                    assert name=="sparse" and body[off:end]==bytes(end-off)
                else:
                    assert span["state"]=="data" and span[tag]==("wal" if key=="runs" else "log")
                    a = span["physical"]
                    assert log[a:a+end-off]==body[off:end]
                off = end
            assert off==len(body)
    assert seen==set(wanted)


def series(exe,old,src):
    for i,seq in enumerate(src.points):
        for method,limit in ((FULL,4),(EMPTY,3)):
            r,b = job(exe,src.img,src.y,*at(seq,method))
            verify(src,r,b,seq,method,ORDER[:min(i,limit)],src.y)
    seq = src.last
    moved,_ = rotate(src.y,src.bs,src.w)
    r,b = job(exe,src.before,moved,"--method",FULL)
    verify(src,r,b,seq,FULL,ORDER,moved)
    amount = sum(map(len,b))
    print("ET05e final",src.bs,"6 points 2 methods",len(b),amount,"wrapped")
    if old:
        expected = tuple(name for name in ORDER if name in ("blank","sparse") or not src.skipped(name,seq))
        r0,b0 = job(old,src.img,src.y,*at(seq))
        verify(src,r0,b0,seq,FULL,expected,src.y,previous=True)
        assert sorted(set(b0).intersection(b))==sorted(b0)
        print("ET05 prior",src.bs,len(b0),sum(map(len,b0)),"gain",len(b)-len(b0),amount-sum(map(len,b0)))

def append_transactions(src,transactions):
    # Supplement a private 4 KiB image with independent test commits.
    from types import SimpleNamespace
    from orphanlog import B,Capture
    assert src.bs==B
    result = bytearray(src.y)
    where = src.w["head"]*B
    sealer = SimpleNamespace(raw=src.y,salt=crc(src.y[1128:1144]))
    for i,records in enumerate(transactions,1):
        body = b"".join(Capture.seal(sealer,records,src.last+i,"ok"))
        assert where+len(body)<len(result) and not any(result[where:where+len(body)])
        result[where:where+len(body)] = body
        where += len(body)
    w = frames(result,B)
    assert int(w["last"])==src.last+len(transactions)
    return bytes(result),int(w["last"])


def page_writes(src,kind):
    bs = src.bs
    no = src.ids["brief"]
    start = inode(src.img,no)
    target = start//bs
    page = src.img[target*bs:target*bs+bs]
    changed = bytearray(src.img)
    field = {"generation":100,"birth":144,"metadata":12,"checksum":124}[kind]
    changed[start+field] ^= 1
    if kind!="checksum":
        fix_inode(changed,no)
    patch = bytes(changed[target*bs:target*bs+bs])
    assert page!=patch
    return [[(target,patch)],[(target,page)]]


def allocation_writes(src,name,mode):
    bs = src.bs
    no = src.ids[name]
    assert bs==4096 and u16(src.img,1024+254)==64
    group = src.img[bs:2*bs]
    target = u32(group,4)
    original = src.img[target*bs:target*bs+bs]
    changed,gdt = bytearray(original),bytearray(group)
    byte,bit = divmod(no-1,8)
    was = bool(changed[byte] & 1<<bit)
    assert was==(name!="blank")
    changed[byte] ^= 1<<bit
    mark = seed(src.img)
    checksum = crc(changed[:u32(src.img,1024+40)//8],mark)
    put16(gdt,26,checksum&65535)
    put16(gdt,58,checksum>>16)
    put16(gdt,14,u16(gdt,14)+(1 if was else -1))
    put16(gdt,30,0)
    put16(gdt,30,crc(gdt[:64],crc(bytes(4),mark))&65535)
    if mode=="repeat":
        return [[(1,group),(target,original)]]*2
    if mode=="descriptor":
        return [[(1,bytes(gdt))],[(1,group)]]
    if mode=="map":
        return [[(target,bytes(changed))],[(target,original)]]
    assert mode=="cycle"
    return [[(target,bytes(changed)),(1,bytes(gdt))],[(target,original),(1,group)]]


def barriers(exe,src):
    for kind in ("generation","birth","metadata","checksum","cycle","descriptor","map","repeat","blank"):
        if kind in ("cycle","descriptor","map","repeat"):
            extra = allocation_writes(src,"brief",kind)
        elif kind=="blank":
            extra = allocation_writes(src,"blank","cycle")
        else:
            extra = page_writes(src,kind)
        y,seq = append_transactions(src,extra)
        for method,count in ((FULL,4),(EMPTY,3)):
            r,b = job(exe,src.img,y,*at(seq,method))
            failed = kind in ("descriptor","map","cycle","blank")
            remove = {"repeat":(), "descriptor":ORDER, "map":ORDER, "blank":("blank",)}
            expected = [n for n in ORDER[:count] if n not in remove.get(kind,("brief",))]
            verify(src,r,b,seq,method,expected,y,issues=failed)
    print("ET05e barriers 9 histories 18 selections 8 partial")


def indexed(src,exe):
    # A list-only index built without a target path must preserve the
    # physical versions when it is later used to recover the same point.
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        j = Job(exe,None,root/"jobs",manifest(root,src.img,src.y),("--driver","ext4"))
        point = at(src.last)
        listing = j.plan(*point,"--list-only","--save-index")
        j.call("run",listing)
        ref = j.report(listing)
        assert not ref.get("receipts") and len(ref["candidates"])==4
        load = j.plan(*point,"--from-index",ref["summary"]["index_id"])
        j.call("run",load)
        r = j.report(load)
        verify(src,r,j.files(load,r),src.last,FULL,ORDER,src.y)
        j.call("resume",load)
        compare(j.report(load),r)
        assert [x["id"] for x in r["candidates"]]==[x["id"] for x in ref["candidates"]]
    target = WANT["alpha"]
    log = one_missing(src.bs,src.places,src.y,src.w)
    flags = (*at(src.last),"--object",str(src.ids["alpha"]))
    r,b = job(exe,src.img,log,*flags)
    assert not b
    c, = r["candidates"]
    hole, = [q for q in c["file"]["runs"] if q["state"]=="missing"]
    assert hole["offset"]==hole["length"]==src.bs
    r,b = job(exe,src.img,log,*flags,"--allow-partial")
    ranges = []
    for row,body in zip(r["receipts"],b,strict=True):
        a = row["logical"]["offset"]
        z = a+len(body)
        assert row["verified"] and body==target[a:z] and (z<=src.bs or a>=2*src.bs)
        ranges.append((a,z))
    cursor = 0
    for a,z in sorted(ranges):
        if cursor==src.bs:
            cursor += src.bs
        assert a==cursor
        cursor = z
    assert cursor==len(target)
    r,b = job(exe,src.img,log,*flags,"--allow-partial","--match-sha256",digest(target))
    assert not b
    print("ET05e index 4 verified partial",len(target)-src.bs,"hash withheld")


def main(exe,old=None):
    require_lab()
    for bs in (1024,2048,4096):
        src = Changes(bs)
        if bs==4096:
            barriers(exe,src)
            indexed(src,exe)
        series(exe,old,src)


if __name__=="__main__":
    main(*sys.argv[1:])

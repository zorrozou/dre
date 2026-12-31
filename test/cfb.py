"""FC03j. Synthetic compound files with an independently known physical end."""
from io import BytesIO
import os
from pathlib import Path
from random import Random
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial
from indexed import deny
from restart import Job as Interrupted, compare, snapshot
from selectfiles import Job
from storage import striped

FREE, END, FAT, DIF = (0xffffffff-i for i in range(4))
MAGIC = bytes.fromhex("d0cf11e0a1b11ae1")


def up(n, step):
    return (n+step-1)//step


def u32(raw, offset):
    return struct.unpack_from("<I", raw, offset)[0]


def entry(name, kind, first, length, left=FREE, right=FREE, child=FREE):
    b = bytearray(128)
    key = (name+"\0").encode("utf-16le")
    b[:len(key)] = key
    struct.pack_into("<HBBIII", b, 64, len(key), kind, 1, left, right, child)
    struct.pack_into("<IQ", b, 116, first, length)
    return b


def sample(unit=512, count=9, nested=False, main=None, name="Main"):
    # Reverse the ordinary stream's physical allocation, interleave two
    # miniature streams, put the directory before all allocator pages.
    assert unit in (512,4096) and (not nested or unit==4096)
    if main is None:
        main = Random(13).randbytes(unit*count-17)
    assert len(main)>=4096
    count = up(len(main),unit)
    nf, extra, per = 0,0,unit//4
    while True:
        total = 1+nf+extra+2+count
        size = up(total,per)
        more = up(max(0,size-109),per-1)
        if size==nf and more==extra:
            break
        nf, extra = size,more
    mini = 1+nf+extra
    pool = mini+1
    raw = bytearray((total+1)*unit)
    raw[:8] = MAGIC
    struct.pack_into("<5H",raw,24,62,3 if unit==512 else 4,65534,9 if unit==512 else 12,6)
    struct.pack_into("<9I",raw,40,int(unit==4096),nf,0,0,4096,mini,1,1+nf if extra else END,extra)
    table = list(range(1,1+nf))+[FREE]*(109+extra*(per-1)-nf)
    struct.pack_into("<109I",raw,76,*table[:109])
    for i in range(extra):
        at = (2+nf+i)*unit
        begin = 109+i*(per-1)
        struct.pack_into(f"<{per}I",raw,at,*table[begin:begin+per-1],2+nf+i if i+1<extra else END)
    fat = [END]+[FAT]*nf+[DIF]*extra+[END,END,END]+list(range(pool+1,total-1))
    assert len(fat)==total
    fat.extend([FREE]*(nf*per-total))
    struct.pack_into(f"<{len(fat)}I",raw,2*unit,*fat)
    first = 4 if nested else 1
    directory = [entry("Root Entry",5,pool,192,child=first),
                 entry(name,2,total-1,len(main),2,3),
                 entry("A",2,0,96),entry("ZephyrRecord",2,1,59)]
    if nested:
        directory.append(entry("Group",1,0,0,child=1))
    for i,row in enumerate(directory):
        at = unit+i*128
        raw[at:at+128] = row
    struct.pack_into(f"<{per}I",raw,(mini+1)*unit,2,END,END,*([FREE]*(per-3)))
    small = bytes(range(96))
    other = b"z"*59
    at = (pool+1)*unit
    raw[at:at+192] = small[:64]+other+bytes(5)+small[64:]+bytes(32)
    for i in range(count):
        at = (total-i)*unit
        block = main[i*unit:i*unit+unit]
        raw[at:at+len(block)] = block
    prefix = "Group/" if nested else ""
    return bytes(raw), {prefix+name:main,prefix+"A":small,prefix+"ZephyrRecord":other}


def oracle(data, want):
    import olefile
    with olefile.OleFileIO(BytesIO(data)) as parsed:
        found = {"/".join(path):parsed.openstream(path).read() for path in parsed.listdir()}
        assert found==want and not parsed.parsing_issues, parsed.parsing_issues


def good(exe, raw, name):
    prefix = b"\xA5"*77
    image = prefix+raw+b"\x66"*8197
    with TemporaryDirectory() as root:
        j = Job(exe,Path(root),"cfb",image)
        result,bodies = j.run("--window",17 if len(raw)<100000 else 8191,"--max-record",len(raw))
        c, = result["candidates"]
        r, = result["receipts"]
        assert c["grade"]=="structured" and c["driver"]=="cfb" and c["codec"]==("xls-biff8" if name.startswith("sheet-") else f"cfb-v{raw[26]}")
        assert c["region"]==dict(offset=len(prefix),length=len(raw))
        assert r["sha256"]==digest(raw) and bodies==[raw]
        assert (j.root/"source").read_bytes()==image
        print("FC03j",name,len(raw),u32(raw,44),u32(raw,72),flush=True)
        return bodies[0]


def change(raw, pos, n, fmt="I"):
    b = bytearray(raw)
    struct.pack_into("<"+fmt,b,pos,n)
    return bytes(b)


def faults(exe, raw, nested, big):
    d,f,m = 512,1024,1536
    main = d+128
    first = u32(raw,main+116)
    alters = [
        (24+2,4,"H"),(30,12,"H"),(34,7),(40,2),(44,FREE),(48,1),(56,512),(60,1),
        (64,0),(68,1),(72,1),(76,2),(80,0),(d+68,1),(d+76,FREE),(d+120,193),
        (main+64,3,"H"),(main+66,1,"B"),(main+67,0,"B"),(main+68,1),(main+72,2),
        (main+76,2),(main+116,1),(main+120,4096),(main+124,FREE),
        (d+256+116,1),(d+384+116,2),(d+384+72,2),(f,0),(f+4,END),(f+8,FAT),
        (f+16,first),(f+4*first,END),(f+4*(first+1),END),(m,1),(m+8,2),(m+12,END)]
    broken = [change(raw,*a) for a in alters]
    broken += [raw[:-1],raw[:1536],raw[:76],raw[:75],raw[:d+256]+raw[main:main+128]+raw[d+384:]]
    broken += [change(nested,*x) for x in [(512,1),(40,2),(4096+4*128+76,4),(4096+4*128+120,1)]]
    nf = u32(big,44)
    pos = (nf+2)*512
    broken += [change(big,*x) for x in [(68,1),(72,0),(pos,1),(pos+508,1),(1024+4*(1+nf),FAT)]]
    for i,disk in enumerate(broken):
        _,cs,rs = trial(exe,disk,["cfb"],"--allow-partial","--max-record",len(big))
        assert not rs and all(c["grade"]!="structured" for c in cs),(i,len(disk),cs[:1])
    for opts in [("--max-record",len(raw)-1),("--read",f"0:{len(raw)-1}"),("--match-sha256",digest(raw+raw))]:
        assert not trial(exe,raw,["cfb"],*opts)[2]
    for at in (0,74,475,d+256+5,f+1,m+10):
        assert not trial(exe,raw,["cfb"],"--gap",f"{at}:1","--allow-partial")[2]
    for at in (2051,len(raw)-99):
        for allow in ([],["--allow-partial"]):
            _,cs,rs = trial(exe,raw,["cfb"],"--gap",f"{at}:7",*allow)
            assert len(cs)==1 and cs[0]["grade"]=="partial"
            assert [r["sha256"] for r in rs]==([digest(raw[:at]),digest(raw[at+7:])] if allow else [])
    print("FC03j damage",len(broken),3,6,4,flush=True)


def index(exe, old, raw, nested):
    with TemporaryDirectory() as tmp:
        src = b"p"*13+raw+nested+bytes(300)
        j = Job(exe,Path(tmp),"cfb",src)
        full,data = j.run("--save-index")
        assert sorted(data)==sorted([raw,nested])
        key = full["summary"]["index_id"]
        for want in data:
            args = ["--match-sha256",digest(want)]
            direct,b = j.run(*args)
            again,c = j.run(*args,"--from-index",key)
            assert b==c==[want] and again["summary"]["reused_index"]==key
            compare(again,direct)
        deny(j,"--gap","100:1","--from-index",key)
        deny(j,"--max-record",len(raw)-1,"--from-index",key)
        if old is not None:
            j.exe = old
            j.plan(fail=True)
        print("FC03j index",len(data),sum(map(len,data)),2,flush=True)


def restart(exe, worker, raw):
    with TemporaryDirectory() as tmp:
        root = Path(tmp)
        b = bytes(513)+raw+bytes(59)
        b += bytes(-len(b)%2048)
        spec = striped(root,b,512,4)
        members = [Path(m["path"]) for m in spec["members"]]
        originals = [m.read_bytes() for m in members]
        ref = None
        for stage in ("run","created","writing","published","done"):
            j = Interrupted(exe,worker,root/stage,spec,("--driver","cfb","--read",f"513:{len(raw)}"))
            p = j.plan("--save-index")
            if stage=="run":
                j.call("run",p)
            else:
                j.stop(p,stage)
                j.call("resume",p)
            r = j.report(p)
            assert j.files(p,r)==[raw]
            assert r["candidates"][0]["region"]==dict(offset=513,length=len(raw))
            if ref is None:
                ref = r
            compare(r,ref)
            saved = snapshot(j.out)
            j.call("resume",p)
            compare(j.report(p),ref)
            assert saved==snapshot(j.out)
        assert originals==[m.read_bytes() for m in members]
        print("FC03j restart",4,513,len(raw),4,flush=True)


def logical(exe, doc):
    import iso9660
    from streams import exercise
    img,_ = iso9660.mini()
    disk = bytearray(img)
    b = iso9660.B
    # Remap the known 3-section file. The directory and unrelated
    # occupants are left intact apart from the two section lengths.
    p = 0
    for where,old,size,flag in ((38,b,2*b,128),(25,b,b,128),(45,101,len(doc)-3*b,0)):
        record = iso9660.directory(b"MULTI.BIN;1",where,old,flag)
        assert disk.count(record)==1
        at = disk.index(record)
        disk[at:at+len(record)] = iso9660.directory(b"MULTI.BIN;1",where,size,flag)
        disk[where*b:where*b+size] = doc[p:p+size]
        p += size
    assert doc not in disk and p==len(doc)
    s,c,r = exercise(exe,disk,"iso9660","--match-sha256",digest(doc),formats=["cfb"])
    assert s["stream_records"]==s["delivered"]==1 and r[0]["sha256"]==digest(doc)
    target, = [x for x in c if x.get("stream_check")]
    assert target["grade"]=="mapped"
    row, = target["stream_check"]["records"]
    assert row["grade"]=="structured" and row["driver"]=="cfb"
    assert row["region"]==dict(offset=0,length=len(doc))
    assert [x["physical"] for x in target["content"]]==[38*b,25*b,45*b]
    # The logical result never authorizes another physical copy.
    assert not trial(exe,disk,["cfb"],"--match-sha256",digest(doc))[2]
    print("FC03j logical",3,len(doc),s["delivered"],s["stream_records"],flush=True)


def chained(exe):
    data,streams = sample(count=30481)
    assert u32(data,72)==2
    oracle(good(exe,data,"chain"),streams)
    first = u32(data,68)
    at = (first+1)*512+508
    for pos,n in ((at,first),(at,END),(at+512,first),(at+4,first-1)):
        _,c,r = trial(exe,change(data,pos,n),["cfb"],"--max-record",len(data),"--allow-partial")
        assert not r and all(x["grade"]!="structured" for x in c)
    print("FC03j chained",4,flush=True)


def workbook(count):
    import xlwt
    buf = BytesIO()
    book = xlwt.Workbook()
    sheet = book.add_sheet("报告")
    second = book.add_sheet("Grid2")
    for i in range(count):
        sheet.write(i,0,"demo %d"%i)
        sheet.write(i,1,i+0.5)
        second.write(i,0,i)
    book.save(buf)
    return buf.getvalue()


def sheets(exe):
    import xlrd
    for count in (2,600):
        b = workbook(count)
        result = good(exe,b,"sheet-"+str(count))
        for data in (b,result):
            doc = xlrd.open_workbook(file_contents=data)
            assert doc.sheet_names()==["报告","Grid2"]
            assert [s.nrows for s in doc.sheets()]==[count,count]
            for i in range(count):
                assert doc.sheet_by_index(0).row_values(i)==["demo %d"%i,i+0.5]
                assert doc.sheet_by_index(1).row_values(i)==[i]
        print("FC03j cells",count,3*count,flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    exe = Path(sys.argv[1]).resolve(strict=True)
    old = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    small, larger, nested, dif = sample(),sample(4096,2),sample(4096,2,True),sample(count=14491)
    for name,(data,streams) in zip(("mini","large","nested","difat"),(small,larger,nested,dif),strict=True):
        got = good(exe,data,name)
        if os.getenv("DRE_SHEETS")=="1":
            oracle(got,streams)
    faults(exe,small[0],nested[0],dif[0])
    logical(exe,small[0])
    index(exe,old,small[0],nested[0])
    if os.getenv("DRE_RESTART_TEST"):
        restart(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),nested[0])
    if os.getenv("DRE_SHEETS")=="1":
        chained(exe)
        sheets(exe)

"""FC03k. Independent BIFF record indices and shell-preserving failures."""
from io import BytesIO
import os
from pathlib import Path
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from binary import trial
import cfb
from cfb import END,FREE,FAT,change,entry,oracle,sample,u32,up,workbook
from indexed import deny
from selectfiles import Job

TAG = "xls-biff8"


def records(data):
    p = 0
    offsets = {}
    while p+4<=len(data):
        kind,n = struct.unpack_from("<HH",data,p)
        if kind==n==0:
            break
        assert p+4+n<=len(data)
        offsets.setdefault(kind,[]).append(p)
        p += 4+n
    assert not any(data[p:]) and p==offsets[10][-1]+4
    return offsets,p


def mini(payload):
    # Reverse the miniature sectors and the physical backing chain.
    assert 512<len(payload)<4096
    units = up(len(payload),64)
    pages = up(units,8)
    b = bytearray((4+pages)*512)
    b[:8] = cfb.MAGIC
    struct.pack_into("<5H",b,24,62,3,65534,9,6)
    struct.pack_into("<9I",b,40,0,1,0,0,4096,2,1,END,0)
    struct.pack_into("<109I",b,76,1,*([FREE]*108))
    b[512:640] = entry("Root Entry",5,pages+2,64*units,child=1)
    b[640:768] = entry("Workbook",2,units-1,len(payload))
    fat = [END,FAT,END,END]+list(range(3,2+pages))
    mini = [END]+list(range(units-1))
    for at,values in ((1024,fat),(1536,mini)):
        struct.pack_into("<128I",b,at,*values,*([FREE]*(128-len(values))))
    for i in range(units):
        page,slot = divmod(units-1-i,8)
        dest = (pages+3-page)*512+slot*64
        chunk = payload[64*i:64*(i+1)]
        b[dest:dest+len(chunk)] = chunk
    return bytes(b)


def recognized(exe,data,expected=None):
    _,c,r = trial(exe,bytes(41)+data+b"tail"*87,["cfb"],"--window",97)
    assert len(c)==len(r)==1 and r[0]["sha256"]==digest(data)
    assert c[0]["region"]==dict(offset=41,length=len(data)) and c[0]["grade"]=="structured"
    assert c[0]["codec"]==(TAG if expected else f"cfb-v{data[26]}"),(expected,c[0]["evidence"][1])
    if expected:
        for value,title in zip(expected,("worksheets","records","nonblank cell positions","shared strings"),strict=True):
            assert f", {value} {title}," in c[0]["evidence"][1]["reason"], (expected,c[0]["evidence"][1])


def trial_records():
    def row(kind,raw=b""):
        return struct.pack("<HH",kind,len(raw))+raw
    def start(kind):
        return row(0x809,struct.pack("<HH",0x600,kind)+bytes(12))
    head = start(5)+row(0x42,struct.pack("<H",1200))+row(0xe0,bytes(20))*16
    sheet = start(0x10)+row(0x81,b"\1\0")
    sheet += row(0x200,struct.pack("<IIHHH",0,1,0,2,0))
    sheet += row(0xfd,bytes(10))+row(0x27e,struct.pack("<HHHI",0,1,1,6))+row(10)
    shared = row(0xfc,struct.pack("<IIHB",1,1,3,0)+b"A")
    shared += row(0x3c,b"\1\x3d\xd8")+row(0x3c,b"\1\x00\xde")+row(10)
    offset = len(head)+13+len(shared)
    head += row(0x85,struct.pack("<IBBBB",offset,0,0,1,0)+b"S")
    return head+shared+sheet


def faults(exe,b,extra):
    rows,end = records(b)
    tab = rows[0x85][0]
    text = rows[0xfc][0]
    sheet = rows[0x809][1]
    size = rows[0x200][0]
    val = rows[0xfd][0]
    number = rows[0x27e][0]
    ws = rows[0x81][0]
    cases = [
        (0,9,"H"),(2,15,"H"),(4,0x500,"H"),(6,16,"H"),(20,0x2f,"H"),
        (rows[0x42][0]+4,65001,"H"),(rows[0xe0][0]+2,21,"H"),
        (tab+2,8225,"H"),(tab+4,sheet+1),(tab+8,3,"B"),(tab+9,2,"B"),
        (tab+10,0,"B"),(tab+11,3,"B"),(tab+12,58,"H" if b[tab+11] else "B"),
        (text+4,0),(text+8,0xffffffff),(text+12,0xffff,"H"),(text+14,8,"B"),
        (rows[10][0]+2,1,"H"),(sheet,10,"H"),(sheet+6,5,"H"),
        (ws+4,0x10,"H"),(ws,0x84,"H"),(size+8,65537),(size+14,257,"H"),
        (size+4,2),(size+12,3,"H"),(val+4,1,"H"),(val+6,2,"H"),(val+8,18,"H"),
        (val+10,9999),(number+6,0,"H"),(rows[10][-1],0x81,"H"),(end+1,4,"B")]
    for pos in rows.get(0x3c,[]):
        cases += [(pos,0xe0,"H"),(pos+4,3,"B")]
    if extra:
        cases += [(rows[0x85][1]+4,sheet),(rows[0x809][2]+4,0x500,"H"),
                  (rows[0x200][1]+8,0),(rows[0xfd][1]+4,0,"H")]
    for i,args in enumerate(cases):
        data=change(b,*args)
        # Each variant retains a complete valid CFB envelope. Only the
        # workbook claim must disappear. Lost content is tested separately.
        try:
            recognized(exe,sample(main=data,name="Workbook")[0])
        except AssertionError as e:
            raise AssertionError((i,args)) from e
    print("FC03k mutations",int(extra),len(cases),flush=True)


def synthetic(exe,old):
    body = trial_records()
    rows,n = records(body)
    stats = (1,sum(map(len,rows.values())),2,1)
    raw = body.ljust(4096,b"\0")
    b,_ = sample(main=raw,name="Workbook")
    wide,_ = sample(4096,main=raw,name="Workbook")
    tiny = mini(body.ljust(769,b"\0"))
    for disk in (b,wide,tiny):
        recognized(exe,disk,stats)
        if old:
            recognized(old,disk)
    print("FC03k synthetic",len(b),len(wide),len(tiny),stats[1],flush=True)
    recognized(exe,sample(4096,nested=True,main=raw,name="Workbook")[0])
    recognized(exe,sample(main=raw,name="Other")[0])
    faults(exe,raw,False)
    with TemporaryDirectory() as temp:
        root = Path(temp)
        src = bytes(517)+b+tiny+wide
        j = Job(exe,root,"cfb",src)
        if old:
            j.exe = old
            previous,_ = j.run("--save-index")
            oldplan = j.plan()
            path = root/"old.json"
            import json
            path.write_text(json.dumps(oldplan))
            j.exe = exe
            cli(exe,"run","--plan",path,"--approve",oldplan["id"],fail=True)
            deny(j,"--from-index",previous["summary"]["index_id"])
        result,data = j.run("--save-index")
        assert sorted(data)==sorted([b,wide,tiny])
        key = result["summary"]["index_id"]
        reused,out = j.run("--from-index",key,"--match-sha256",digest(tiny))
        assert out==[tiny] and reused["summary"]["reused_index"]==key
        assert reused["candidates"][0]["codec"]==TAG
        for at in (len(b)-470,len(b)-1,5*512+19):
            _,cs,rs = trial(exe,b,["cfb"],"--gap",f"{at}:1","--allow-partial")
            assert len(cs)==1 and cs[0]["grade"]=="partial" and cs[0]["codec"]!=TAG
            want = [(off,digest(part)) for off,part in ((0,b[:at]),(at+1,b[at+1:])) if part]
            assert [(r["logical"]["offset"],r["sha256"]) for r in rs]==want,(at,rs,want)
        print("FC03k selection",len(data),sum(map(len,data)),3,flush=True)
    if os.getenv("DRE_RESTART_TEST"):
        cfb.restart(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),tiny)
        print("FC03k restart",4,513,len(tiny),flush=True)


def validate_cells(data,count):
    import xlrd
    with xlrd.open_workbook(file_contents=data) as doc:
        assert doc.sheet_names()==["报告","Grid2"]
        first,second = doc.sheets()
        assert first.nrows==second.nrows==count
        for i in range(count):
            assert first.row_values(i)==["demo %d"%i,i+0.5]
            assert second.row_values(i)==[i]


def independent(exe,old):
    import olefile
    for count in (2,600,2400):
        doc=workbook(count)
        with olefile.OleFileIO(BytesIO(doc)) as ole:
            body=ole.openstream("Workbook").read()
        rows,end=records(body)
        stats=(2,sum(map(len,rows.values())),count*3,count)
        sizes=[]
        samples=[doc]
        for unit in (512,4096):
            alternate,want=sample(unit,name="Workbook",main=body)
            oracle(alternate,want)
            samples.append(alternate)
        if count==2:
            alternate=mini(body[:end])
            oracle(alternate,{"Workbook":body[:end]})
            samples.append(alternate)
        for data in samples:
            recognized(exe,data,stats)
            sizes.append(len(data))
        with TemporaryDirectory() as temp:
            j=Job(exe,Path(temp),"cfb",b"".join(samples))
            fresh,got=j.run()
            assert sorted(got)==sorted(samples)
            for data in got:
                # xlrd 2.0.2 uses a fixed 512-byte header offset. Validate
                # a V4 container via olefile, then feed its exact stream
                # to the independent BIFF reader.
                if data[26]==4:
                    with olefile.OleFileIO(BytesIO(data)) as verified:
                        data=verified.openstream("Workbook").read()
                    assert data==body
                validate_cells(data,count)
            if old:
                j.exe=old
                prior,answers=j.run()
                assert sorted(answers)==sorted(got)
                assert fresh["summary"]["read_bytes"]-prior["summary"]["read_bytes"]==sum(
                    len(body) if x!=3 else end for x in range(len(samples)))
        if count==2400:
            assert len(rows.get(0x3c,[]))>=2
        print("FC03k sheets",count,len(samples),stats[1],len(rows.get(0x3c,[])),
              sum(sizes),count*3*len(samples),flush=True)
        if count==2:
            faults(exe,body,True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    exe=Path(sys.argv[1]).resolve(strict=True)
    old=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    synthetic(exe,old)
    if os.getenv("DRE_SHEETS")=="1":
        independent(exe,old)

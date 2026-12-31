"""FC03l. ZIP verification and SpreadsheetML structure are independent."""
from io import BytesIO
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from zipfile import ZipFile

from acceptance import cli,digest
from binary import trial
from indexed import deny
from restart import Job as Interrupted,compare,snapshot
from selectfiles import Job
from storage import striped
from zip_documents import parts
from ziparchives import archive,check

TYPES = "[Content_Types].xml"
ROOT = "_rels/.rels"
BOOK = "xl/workbook.xml"
RELS = "xl/_rels/workbook.xml.rels"
SHEET = "xl/worksheets/sheet1.xml"
TEXT = "xl/sharedStrings.xml"


def contents(raw):
    with ZipFile(BytesIO(raw)) as z:
        assert z.testzip() is None
        return {name:z.read(name) for name in z.namelist()}


def packed(items,method=8,**kwargs):
    return archive([(name,data,method) for name,data in items.items()],**kwargs)


def expect(exe,doc,want=None,wide=False,window=97):
    # Add unrelated content, including a possible local header, at both ends.
    prefix = b"PK\x03\x04"+bytes(73)
    summary,cs,rs = trial(exe,prefix+doc+b"PK\x03\x04"+bytes(133),["zip"],"--window",window)
    assert len(cs)==len(rs)==1 and rs[0]["sha256"]==digest(doc)
    c=cs[0]
    assert c["region"]==dict(offset=len(prefix),length=len(doc)) and c["grade"]=="verified"
    kind=("zip64" if wide else "zip")+("-xlsx" if want else "")
    assert c["codec"]==kind,(c["codec"],kind,c["evidence"][1])
    if want:
        evidence=c["evidence"][1]["reason"]
        for v,field in zip(want,("worksheets","cell records","shared strings","string references"),strict=True):
            assert f", {v} {field}," in evidence,(v,evidence)
    return summary["read_bytes"]


def malformed(exe,items,more=False):
    variants=[]
    def edit(file,prior,after):
        assert prior in items[file],(file,prior)
        variants.append(packed(dict(items,**{file:items[file].replace(prior,after,1)})))
    if not more:
        for name in (TYPES,ROOT,BOOK,RELS,SHEET):
            variants.append(packed({k:v for k,v in items.items() if k!=name}))
        for key in ("XL/workbook.xml",BOOK,"../extra.xml","xl/../book.xml","xl/vbaProject.bin","xl/%2e%2e/z","x:y"):
            variants.append(archive([(k,v,8) for k,v in items.items()]+[(key,b"extra",0)]))
        for path,a,b in [
                (ROOT,b"/officeDocument\"",b"/chart\""),(ROOT,b"xl/workbook.xml",b"../xl/workbook.xml"),
                (ROOT,b"Target=",b'TargetMode="External" Target='),
                (RELS,b"rId1",b"rId8"),(RELS,b"worksheets/sheet1.xml",b"/xl/workbook.xml"),
                (RELS,b"/worksheet\"",b"/chartsheet\""),(RELS,b"s/worksheet",b"s/missing"),
                (TYPES,b"sheet.main+xml",b"template.main+xml"),
                (TYPES,b"worksheet+xml",b"styles+xml"),(TYPES,b"Extension=\"rels\"",b"Extension=\"r\""),
                (BOOK,b'sheetId="1"',b'sheetId="0"'),(BOOK,b'r:id="rId1"',b'r:id="rId2"'),
                (BOOK,b'<sheet name',b'<sheet state="hidden" name'),
                (BOOK,b'xmlns:r=',b'xmlns:q='),(BOOK,b'2006/main',b'2006/other'),
                (BOOK,b'<workbook ',b'<!DOCTYPE workbook><workbook '),
                (BOOK,b'</workbook>',b'</workbook><workbook/>'),
                (SHEET,b'<sheetData>',b'<sheetData/><sheetData>'),
                (SHEET,b'r="1"',b'r="2"'),(SHEET,b'r="A1"',b'r="XFE1"'),
                (SHEET,b'r="A1"',b'r="A1" r="A1"'),(SHEET,b'<v>7301',b'<v>not-a-number'),
                (SHEET,b'<v>7301</v>',b'<v>1</v><v>2</v>'),
                (SHEET,b'<c r=',b'<c t="s" r='),(SHEET,b'</worksheet>',b'')]:
            edit(path,a,b)
    else:
        for path,a,b in [
                (BOOK,b'Grid2',"原始数据".encode()),(BOOK,b'sheetId="2"',b'sheetId="1"'),
                (BOOK,b'r:id="rId2"',b'r:id="rId1"'),(RELS,b'Id="rId2"',b'Id="rId1"'),
                (RELS,b'sheet2.xml',b'sheet1.xml'),(RELS,b'/sharedStrings"',b'/theme"'),
                (TYPES,b'sharedStrings+xml',b'worksheet+xml'),
                (SHEET,b'<v>0</v>',b'<v>2</v>'),(SHEET,b'A1:C2',b'A1:C1'),
                (SHEET,b'r="B1"',b'r="A1"'),(SHEET,b'r="2"',b'r="1"'),
                (SHEET,b't="b"><v>0',b't="b"><v>4'),
                (TEXT,b'uniqueCount="2"',b'uniqueCount="3"'),(TEXT,b'count="2"',b'count="7"'),
                (TEXT,b'<si>',b'<si/><si>'),(TEXT,b'<si>',b'<si><t>extra</t>')]:
            edit(path,a,b)
    for i,raw in enumerate(variants):
        check(raw)
        try:
            expect(exe,raw)
        except AssertionError as e:
            raise AssertionError(("workbook evidence should be absent",i)) from e
    print("FC03l relink",int(more),len(variants),flush=True)


def loss(exe,items):
    doc=packed(items,method=0)
    offset=doc.index(items[SHEET])+33
    for allow in ([],["--allow-partial"]):
        _,cs,rs=trial(exe,doc,["zip"],"--gap",f"{offset}:9",*allow)
        assert cs[0]["grade"]=="partial" and cs[0]["codec"]=="zip"
        assert [r["sha256"] for r in rs]==([digest(doc[:offset]),digest(doc[offset+9:])] if allow else [])
    corrupt=bytearray(doc)
    corrupt[offset]^=1
    assert not trial(exe,corrupt,["zip"],"--allow-partial")[2]
    full=sum(map(len,items.values()))
    for limit,grade,kind in ((1,"structured","zip"),(full-1,"structured","zip"),(full,"verified","zip-xlsx")):
        _,c,r=trial(exe,doc,["zip"],"--max-expanded",limit)
        assert len(r)==1 and c[0]["grade"]==grade and c[0]["codec"]==kind
    for opt in (("--read",f"1:{len(doc)-1}"),("--max-record",len(doc)-1),("--match-sha256",digest(doc+b"!"))):
        assert not trial(exe,doc,["zip"],*opt)[2]
    print("FC03l cuts",2,1,3,3,flush=True)


def restart(exe,worker,doc):
    with TemporaryDirectory() as temp:
        root=Path(temp)
        b=bytes(513)+doc+bytes(37)
        spec=striped(root,b+bytes(-len(b)%2048),512,4)
        paths=[Path(m["path"]) for m in spec["members"]]
        originals=[p.read_bytes() for p in paths]
        ref=None
        for stage in ("run","created","writing","published","done"):
            j=Interrupted(exe,worker,root/stage,spec,("--driver","zip","--read",f"513:{len(doc)}"))
            p=j.plan("--save-index")
            if stage=="run":
                j.call("run",p)
            else:
                j.stop(p,stage)
                j.call("resume",p)
            r=j.report(p)
            assert j.files(p,r)==[doc] and r["candidates"][0]["codec"]=="zip64-xlsx"
            if ref is None:
                ref=r
            compare(r,ref)
            before=snapshot(j.out)
            j.call("resume",p)
            compare(j.report(p),ref)
            assert before==snapshot(j.out)
        assert originals==[p.read_bytes() for p in paths]
        print("FC03l restart",4,513,len(doc),flush=True)


def logical(exe,doc):
    import iso9660
    from streams import exercise
    image,_ = iso9660.mini()
    b = iso9660.B
    prefix = 3*b//4
    assert prefix+len(doc)<2*b
    payload=(bytes(prefix)+doc).ljust(2*b+101,b"!")
    raw=bytearray(image)
    for i,block in enumerate((38,25,45)):
        part=payload[i*b:i*b+b]
        raw[block*b:block*b+len(part)]=part
    assert doc not in raw
    s,c,r=exercise(exe,raw,"iso9660","--match-sha256",digest(payload),formats=["zip"])
    obj,=[x for x in c if x.get("stream_check")]
    found,=obj["stream_check"]["records"]
    assert obj["grade"]=="mapped" and found["codec"]=="zip-xlsx" and found["grade"]=="verified"
    assert found["region"]==dict(offset=prefix,length=len(doc))
    assert len(r)==1 and r[0]["sha256"]==digest(payload) and s["written"]==len(payload)
    print("FC03l stream",prefix,len(doc),len(payload),len(r),flush=True)


def basic(exe,old):
    (word,doc),_=parts()
    items=contents(doc)
    cases=[doc,packed(dict(reversed(list(items.items())))),packed(items,0),packed(items,stream=True),
           packed(items,small=True),packed(items,small=True,stream=True)]
    expect(exe,word)
    for i,raw in enumerate(cases):
        check(raw)
        size=expect(exe,raw,(1,1,0,0),i>=4,17)
        if old:
            assert size==expect(old,raw,None,i>=4,17)
    print("FC03l layout",len(cases),sum(map(len,cases)),flush=True)
    malformed(exe,items)
    loss(exe,items)
    logical(exe,doc)
    with TemporaryDirectory() as temp:
        j=Job(exe,Path(temp),"zip",b"".join(cases))
        if old:
            j.exe=old
            earlier,_=j.run("--save-index")
            p=j.plan()
            path=j.root/"old.json"
            path.write_text(json.dumps(p))
            j.exe=exe
            cli(exe,"run","--plan",path,"--approve",p["id"],fail=True)
            deny(j,"--from-index",earlier["summary"]["index_id"])
        full,bodies=j.run("--save-index")
        assert sorted(bodies)==sorted(cases)
        key=full["summary"]["index_id"]
        for item in (cases[0],cases[-1]):
            flags=("--match-sha256",digest(item))
            original,data=j.run(*flags)
            indexed,again=j.run(*flags,"--from-index",key)
            assert data==again==[item]
            compare(indexed,original)
        print("FC03l selected",len(cases),2,flush=True)
    if os.getenv("DRE_RESTART_TEST"):
        restart(exe,Path(os.environ["DRE_RESTART_TEST"]).resolve(strict=True),cases[-1])


def generated(which,count):
    import openpyxl,xlsxwriter
    buf = BytesIO()
    if which=="xlsxwriter":
        book = xlsxwriter.Workbook(buf,{"in_memory":True})
        s,t = book.add_worksheet("原始数据"),book.add_worksheet("Grid2")
    else:
        book = openpyxl.Workbook()
        s=book.active
        s.title="原始数据"
        t=book.create_sheet("Grid2")
    for row in range(count):
        a=["样例 %d"%(row%17),row+0.5,bool(row%2)]
        b=[row]
        if which=="xlsxwriter":
            s.write_row(row,0,a)
            t.write_row(row,0,b)
        else:
            s.append(a)
            t.append(b)
    if which=="xlsxwriter":
        book.close()
    else:
        book.save(buf)
        book.close()
    return buf.getvalue()


def independent(exe,old):
    import openpyxl
    for which in ("xlsxwriter","openpyxl"):
        for n in (2,3200):
            raw=generated(which,n)
            target=(2,n*4,min(n,17),n) if which=="xlsxwriter" else (2,n*4,0,0)
            size=expect(exe,raw,target)
            if old:
                assert size==expect(old,raw)
            with TemporaryDirectory() as tmp:
                j=Job(exe,Path(tmp),"zip",b"a"*79+raw+bytes(124))
                _,bodies=j.run()
                assert bodies==[raw]
                doc=openpyxl.load_workbook(BytesIO(bodies[0]),read_only=True,data_only=True,keep_links=False)
                try:
                    assert doc.sheetnames==["原始数据","Grid2"]
                    a,b=doc.worksheets
                    assert a.max_row==b.max_row==n
                    for i,(left,right) in enumerate(zip(a.values,b.values,strict=True)):
                        assert left==("样例 %d"%(i%17),i+0.5,bool(i%2)) and right==(i,)
                    assert i+1==n
                finally:
                    doc.close()
            print("FC03l cells",which,n,n*4,target[2],target[3],flush=True)
            if n==2 and which=="xlsxwriter":
                malformed(exe,contents(raw),True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    exe=Path(sys.argv[1]).resolve(strict=True)
    old=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    basic(exe,old)
    if os.getenv("DRE_SHEETS")=="1":
        independent(exe,old)

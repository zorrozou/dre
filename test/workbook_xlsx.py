"""RU04a. Locate text using generated workbooks without returning cell contents."""
from base64 import b64encode
from io import BytesIO
import json
import os
from pathlib import Path
import subprocess
import sys

from acceptance import digest
from xlsx import SHEET, BOOK, RELS, TEXT, packed, parts, contents, expect, generated

TAG="RU04a"


def lookup(worker,queries):
    data=[dict(Data=b64encode(b).decode(),Text=t,Contains=c,Limit=limit) for b,t,c,limit in queries]
    proc=subprocess.run([worker,"-test.run=^TestWorkbookPipe$"],input=json.dumps(data).encode(),timeout=90,
                        env=dict(os.environ,DRE_WORKBOOK_PIPE="1"),capture_output=True)
    assert proc.returncode==0,proc.stderr[-180:]
    rows,=[json.loads(line) for line in proc.stdout.splitlines() if line.startswith(b"[")]
    assert len(rows)==len(queries)
    return rows


def verify(r,b,fmt,sheets,hidden,cells,text,total,limit,hits):
    expected=dict(format=fmt,sha256=digest(b),bytes=len(b),sheets=sheets,hidden_sheets=hidden,cells=cells,
                  text_cells=text,matches=total,truncated=total>limit)
    if hits:
        expected["hits"]=[dict(sheet=i,row=row,column=col) for i,row,col in hits[:limit]]
    assert len(hits)==total and r==expected,(r,expected)


def plain(worker,exe,old):
    (word,book),_ = parts()
    doc=contents(book)
    tag="松石 & 苍兰"
    payload = ('<c r="A1" t="inlineStr"><is><t>松石 &amp; 苍兰</t></is></c>'
               '<c r="C1" t="inlineStr"><is><t>松石 &amp; 苍兰 A</t></is></c>'
               '<c r="ZZ1" t="str"><f>hiddenFormula</f><v>松石 &amp; 苍兰</v></c>').encode()
    anchor=b'<c r="A1"><v>7301</v></c>'
    assert anchor in doc[SHEET]
    doc[SHEET]=doc[SHEET].replace(anchor,payload)
    variants=[packed(doc),packed(dict(reversed(list(doc.items())))),packed(doc,0),packed(doc,stream=True),
              packed(doc,small=True),packed(doc,small=True,stream=True)]
    query=[]
    for i,b in enumerate(variants):
        count=expect(exe,b,(1,3,0,0),i>=4)
        if old:
            assert count==expect(old,b,(1,3,0,0),i>=4)
        query.extend([(b,tag,False,9),(b,"苍兰",True,1),(b,"hiddenFormula",True,1)])
    results=lookup(worker,query)
    for i,(r,(b,_,_,limit)) in enumerate(zip(results,query,strict=True)):
        hits=[(1,1,1),(1,1,3)][:([1,2,0][i%3])]
        verify(r,b,"zip64-xlsx" if i>=12 else "zip-xlsx",1,0,3,2,len(hits),limit,hits)
    # Valid CRCs do not make a contradictory workbook searchable.
    bad=[word,book+b"tail",b"head"+book,book+book,variants[0][:-1]]
    for path,needle,replacement in [
            (SHEET,b"C1",b"A1"),(SHEET,b'ZZ1',b'XFE1'),(SHEET,b't="inlineStr"',b't="s"'),
            (BOOK,b'r:id="rId1"',b'r:id="absent"'),(RELS,b'Target=',b'TargetMode="External" Target=')]:
        assert needle in doc[path]
        bad.append(packed(dict(doc,**{path:doc[path].replace(needle,replacement,1)})))
    extra=packed(doc,comment=b"PK\x05\x06"+bytes(18))
    bad.append(extra)
    assert lookup(worker,[(v,tag,False,1) for v in bad])==[None]*len(bad)
    if old:
        print("XLSX prior same discovery",len(variants))
    print(TAG,"packages",len(variants),len(results),len(bad))


def reference(worker):
    import openpyxl
    counts=[]
    for tool in ("xlsxwriter","openpyxl"):
        raw=generated(tool,3200)
        book=openpyxl.load_workbook(BytesIO(raw),read_only=True,keep_links=False,data_only=False)
        cells=[]
        try:
            for i,sheet in enumerate(book.worksheets,1):
                for row in sheet.iter_rows():
                    for cell in row:
                        if isinstance(cell.value,str) and cell.data_type=="s":
                            cells.append((i,cell.row,cell.column,cell.value))
        finally:
            book.close()
        assert len(cells)==3200
        terms=[("样例 2",False,3),("例 1",True,13),("样例",True,256),("missing",False,1),("样例 0",False,239)]
        parts=contents(raw)
        cases=[raw,packed(dict(reversed(list(parts.items()))),small=True)]
        queries=[(data,*t) for data in cases for t in terms]
        for r,(b,word,contains,limit) in zip(lookup(worker,queries),queries,strict=True):
            hits=[(i,row,col) for i,row,col,v in cells if (word in v if contains else word==v)]
            verify(r,b,"zip-xlsx" if b==raw else "zip64-xlsx",2,0,12800,len(cells),len(hits),limit,hits)
            counts.append(len(hits))
        if tool=="xlsxwriter":
            assert TEXT in parts
            wrong=packed(dict(parts,**{TEXT:parts[TEXT].replace(b'count="3200"',b'count="1"',1)}))
            assert lookup(worker,[(wrong,"样例",True,1)])==[None]
    print("XLSX independent reference",len(counts),*counts[:5])


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    worker,exe=(Path(p).resolve(strict=True) for p in sys.argv[1:3])
    plain(worker,exe,Path(sys.argv[3]).resolve(strict=True) if len(sys.argv)>3 else None)
    if os.environ.get("DRE_SHEETS")=="1":
        reference(worker)

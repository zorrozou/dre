"""RU04b. Find text in complete BIFF8 files on independent CFB layouts."""
from io import BytesIO
import os
from pathlib import Path
import struct
import sys

from biff import change, mini, records, recognized, sample, trial_records, workbook
from workbook_xlsx import lookup, verify

TAG="RU04b"
WORD="A😀"


def ordered(body):
    index,_=records(body)
    start=index[0x85][0]
    shared=index[0xfc][0]
    sheet=index[0x809][1]
    sst=change(body[shared:sheet],4,3)
    one=body[sheet:]
    first=start+3*(shared-start)+len(sst)
    original=body[start:shared]
    def tab(i):
        stamp=change(original,4,first+(2-i)*len(one))
        return change(change(stamp,8,2 if i==1 else 0,"B"),12,ord("A")+i,"B")
    def grid(i):
        arg=one
        pos=index[0x200][0]-sheet
        arg=change(change(arg,pos+4,i),pos+8,i+1)
        for k in (0xfd,0x27e):
            arg=change(arg,index[k][0]-sheet+4,i,"H")
        return arg
    return body[:start]+b"".join(tab(i) for i in range(3))+sst+b"".join(grid(i) for i in (2,1,0))


def basic(worker,exe,old):
    small=trial_records()
    rows,_=records(small)
    raw=small.ljust(4096,b"\0")
    disks=[sample(n,main=raw,name="Workbook")[0] for n in (512,4096)]
    disks.append(mini(small.ljust(769,b"\0")))
    reference=(1,sum(map(len,rows.values())),2,1)
    queries=[]
    for b in disks:
        recognized(exe,b,reference)
        if old:
            recognized(old,b,reference)
        queries.extend([(b,WORD,False,3),(b,"😀",True,1),(b,"A",False,1),(b,"S",False,1)])
    for i,(r,(b,_,_,limit)) in enumerate(zip(lookup(worker,queries),queries,strict=True)):
        hits=[(1,1,1)] if i%4<2 else []
        verify(r,b,"xls-biff8",1,0,2,1,len(hits),limit,hits)

    tabs=ordered(small).ljust(4096,b"\0")
    alt=[sample(n,main=tabs,name="Workbook")[0] for n in (512,4096)]
    cases=[(b,WORD,False,n) for b in alt for n in (1,2)]
    for r,(b,_,_,limit) in zip(lookup(worker,cases),cases,strict=True):
        verify(r,b,"xls-biff8",3,1,6,2,2,limit,[(1,1,1),(3,3,1)])
    bad=[sample(4096,nested=True,main=raw,name="Workbook")[0],sample(main=raw,name="Other")[0],
         disks[0][:-1],disks[2]+b"tail",b"head"+disks[1],disks[1]+disks[0]]
    for patch in [(rows[0x3c][0]+4,2,"B"),(rows[0x3c][1]+5,65,"H"),(rows[0xfd][0]+10,2),
                  (rows[0xfc][0]+4,2),(rows[0x85][0]+8,1,"B"),(rows[10][-1],1,"H"),
                  (rows[0x42][0],0x2f,"H"),(len(raw)-1,1,"B")]:
        bad.append(sample(main=change(raw,*patch),name="Workbook")[0])
    assert lookup(worker,[(b,WORD,False,1) for b in bad])==[None]*len(bad)
    if old:
        print("BIFF prior same discovery",len(disks))
    print(TAG,"packages",len(disks),len(queries),len(cases),len(bad))


def reference(worker):
    import olefile
    import xlrd
    ncases=continued=0
    for n in (2,600,2400):
        data=workbook(n)
        with olefile.OleFileIO(BytesIO(data)) as stream:
            raw=stream.openstream("Workbook").read()
        rows,end=records(raw)
        continued+=len(rows.get(0x3c,[]))
        images=[data]+[sample(unit,main=raw,name="Workbook")[0] for unit in (512,4096)]
        if n==2:
            images.append(mini(raw[:end]))
        with xlrd.open_workbook(file_contents=data) as doc:
            cells=[(i,r+1,col+1,s.cell_value(r,col)) for i,s in enumerate(doc.sheets(),1)
                   for r in range(s.nrows) for col in range(s.ncols) if s.cell_type(r,col)==xlrd.XL_CELL_TEXT]
        assert len(cells)==n
        tests=[("demo 1",False,1),("demo",True,7),("0.5",False,1),("demo "+str(n-1),False,11),
               ("mo 2",True,256)]
        queries=[(image,*test) for image in images for test in tests]
        for report,(image,term,contains,limit) in zip(lookup(worker,queries),queries,strict=True):
            hits=[(i,r,c) for i,r,c,v in cells if (term in v if contains else term==v)]
            verify(report,image,"xls-biff8",2,0,3*n,n,len(hits),limit,hits)
            ncases+=1
    assert continued>0
    print("BIFF independent reference",ncases,continued)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    worker,exe=(Path(p).resolve(strict=True) for p in sys.argv[1:3])
    basic(worker,exe,Path(sys.argv[3]).resolve(strict=True) if len(sys.argv)>3 else None)
    if os.environ.get("DRE_SHEETS")=="1":
        reference(worker)

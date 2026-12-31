"""Optional offline o200k_base comparison. Only generated XLSX files are used."""
from copy import deepcopy
from io import BytesIO
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from workbook_receipt import job, command, CAP
from xlsx import generated

TERM="样例 2"


def packed(obj):
    return json.dumps(obj,ensure_ascii=False,separators=(",",":"))+"\n"


def compare(exe,root,count,enc):
    import openpyxl
    data=generated("xlsxwriter",count)
    j,p,seal,who,path=job(exe,root/str(count),"zip",data)
    assert path.read_bytes()==data
    # Independent caller. Ship only literal strings, no formulas, numbers,
    # booleans, formatting or cell titles. Use compact coordinate tuples.
    facts=[]
    cells=0
    doc=openpyxl.load_workbook(BytesIO(data),read_only=True,data_only=False,keep_links=False)
    try:
        for i,sheet in enumerate(doc.worksheets,1):
            for row in sheet.iter_rows():
                for cell in row:
                    cells+=1
                    if cell.data_type=="s":
                        facts.append([i,cell.row,cell.column,cell.value])
    finally:
        doc.close()
    assert len(facts)==count and cells==4*count
    found=[dict(sheet=i,row=r,column=c) for i,r,c,v in facts if v==TERM]
    header=dict(job_id=p["id"],snapshot=seal,candidate_id=who,
                workbook=dict(format="zip-xlsx",sha256=digest(data),bytes=len(data),sheets=2,hidden_sheets=0,
                              cells=cells,text_cells=len(facts)))
    for limit in (3,256):
        args=command(j,p,seal,who,CAP,CAP,limit)
        raw=subprocess.run(args,input=TERM+"\n",capture_output=True,check=True,text=True,timeout=60).stdout
        direct=deepcopy(header)
        direct["workbook"].update(matches=len(found),truncated=len(found)>limit,hits=found[:limit])
        assert json.loads(raw)==direct and TERM not in raw
        # A caller with its own filter can already return the same JSON.
        assert packed(direct)==raw
        expanded=deepcopy(header)
        expanded["workbook"]["values"]=facts
        def tokens(v):
            return len(enc.encode_ordinary(v))
        print("Workbook token sample",len(facts),len(found),limit,tokens(packed(expanded)),
              tokens(raw),tokens(packed(direct)),tokens(packed(facts)),flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    if not os.environ.get("TIKTOKEN_CACHE_DIR"):
        raise SystemExit("use a local tokenizer cache")
    import tiktoken
    import tiktoken.load
    def offline(*args,**kwargs):
        raise RuntimeError("cached o200k_base required")
    tiktoken.load.read_file=offline
    assert tiktoken.__version__=="0.12.0"
    enc=tiktoken.get_encoding("o200k_base")
    with TemporaryDirectory() as td:
        for n in (20,3200,32000):
            compare(Path(sys.argv[1]).resolve(strict=True),Path(td),n,enc)

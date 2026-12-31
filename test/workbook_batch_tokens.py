"""Optional offline comparison of verified single and grouped replies."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from workbook_batch import command, deliveries
from workbook_receipt import CAP, TERM, example, command as one


def reply(command,enc):
    out=subprocess.run(command,input=TERM+"\n",capture_output=True,check=True,text=True,timeout=30)
    assert TERM not in out.stdout and not out.stderr
    return json.loads(out.stdout),len(enc.encode_ordinary(out.stdout))


def compare(exe,root,copies,unique,enc):
    x,n=example()
    assert x.endswith(b"++")
    # Change only the ZIP comment. Every workbook has one matching cell
    # but the whole-file digests distinguish different physical versions.
    files=[x[:-2]+f"{i%unique:02d}".encode() for i in range(copies)]
    j,p,seal,ids,paths=deliveries(exe,root/f"{copies}-{unique}",files)
    by_id={}
    total=0
    for i,path,data in zip(ids,paths,files,strict=True):
        raw,count=reply(one(j,p,seal,i,CAP,CAP,1),enc)
        assert raw["job_id"]==p["id"] and raw["snapshot"]==seal and raw["candidate_id"]==i
        row=raw["workbook"]
        assert row["sha256"]==digest(data) and row["bytes"]==len(data) and path.read_bytes()==data
        assert row["matches"]==1 and row["hits"]==[dict(sheet=1,row=1,column=1)]
        by_id[i]=row
        total+=count
    batch,used=reply(command(j,p,seal,ids,CAP,n*unique,256),enc)
    assert batch["checked"]==copies and batch["read_bytes"]==copies*len(x) and batch["expanded_bytes"]==unique*n
    assert batch["job_id"]==p["id"] and batch["snapshot"]==seal and not batch["truncated"]
    assert batch["distinct"]==batch["searched"]==batch["matches"]==batch["returned"]==unique
    assert batch["unsupported"]==0
    for group in batch["groups"]:
        assert group["status"]=="searched"
        for i in group["candidate_ids"]:
            assert by_id.pop(i)==dict(group["workbook"],sha256=group["sha256"],bytes=group["bytes"])
    assert not by_id
    print("Workbook grouped sample",copies,unique,total,used,batch["read_bytes"],batch["expanded_bytes"],flush=True)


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
        for copies,unique in [(1,1),(8,8),(64,64),(64,8),(64,1)]:
            compare(Path(sys.argv[1]).resolve(strict=True),Path(td),copies,unique,enc)

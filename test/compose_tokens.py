"""Optional offline measurement of one generated configuration step."""
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from compose_md import inspect
from member_disks import grant, table, OPTION
from md import DEVICE, UUID, header
from querytokens import offline
from xfsphases import require_lab


def measure(exe,enc,level,width):
    with TemporaryDirectory() as td:
        root=Path(td)
        members=[]
        for i in range(width):
            block=bytearray(DEVICE)
            pos,b=header(width-i-1,level=level,count=width,unit=0 if level==1 else 65536,
                         layout=0 if level==1 else 2)
            block[pos:pos+len(b)]=b
            data,_=table(512,"gpt",[block])
            members.append(grant(root,i,data))
        plan,_,r=inspect(exe,root,dict(members=members),"--inspect-md",OPTION)
        assert r["summary"]["status"]=="completed"
        new=cli(exe,"compose","--plan",plan,"--array",UUID.hex())
        # Construct the compact pre-feature alternative using the same
        # partition observations. Single character prefixes, no indentation,
        # no optional size for a root array and no new probe digest.
        views=[]
        inputs=[]
        for i,d in enumerate(r["md"]["disks"]):
            part,=d["partitions"]
            key=f"p{i}"
            inputs.append(key)
            views.append(dict(id=key,kind="slice",inputs=[d["id"]],**part["span"]))
        views.append(dict(id="a",kind="md",inputs=inputs,
                          md=dict(array=UUID.hex(),events=37)))
        legacy=dict(members=members,views=views,target="a")
        # Both graphs must actually read the same array with independent
        # approved inspections. The labels are synthetic zeros in this test.
        for i,graph in enumerate((legacy,new)):
            job=root/str(i)
            job.mkdir()
            _,_,report=inspect(exe,job,graph,"--inspect-lvm")
            got,=report["assemblies"]
            assert got["array"]==UUID.hex() and got["level"]==level
            if not i:
                before=got["length"]
            else:
                assert before==got["length"]==new["views"][-1]["length"]
        for m in members:
            m["path"]=Path(m["path"]).name
        direct=json.dumps(legacy,separators=(",",":"))
        cmd=f"dre compose --plan inspection.json --array {UUID.hex()} > storage.json"
        a,b=map(lambda s:len(enc.encode_ordinary(s)),(direct,cmd))
        print("MP01c tokens",level,width,len(direct),len(cmd),a,b,a-b,flush=True)


if __name__=="__main__":
    require_lab()
    if not os.getenv("TIKTOKEN_CACHE_DIR"):
        raise SystemExit("use the cached encoding")
    import tiktoken
    import tiktoken.load
    tiktoken.load.read_file=offline
    assert tiktoken.__version__=="0.12.0"
    enc=tiktoken.get_encoding("o200k_base")
    for level,width in ((1,2),(5,4),(6,8)):
        measure(Path(sys.argv[1]).resolve(),enc,level,width)

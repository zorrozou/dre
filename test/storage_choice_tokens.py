"""Optional offline measurement. Count all returned inventory or list bytes."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from compose_md import inspect
from member_disks import grant, table, OPTION
from md import DEVICE, header
from querytokens import offline
from xfsphases import require_lab


from storage_choices import key,page,many
from lvm import group,pv
from restart import encoded
from lvmsnapshot import image,basecase
from lvmbranch import fixture


def counts(exe,enc,label,plan,inv,total):
    def tokens(obj):
        return len(enc.encode_ordinary(encoded(obj).decode()))
    # Model-written shell examples, same working directory. Job ID already
    # stored in a variable, and only the relevant inventory reaches the model.
    command=lambda s:len(enc.encode_ordinary(s))
    inventory="md" if label.startswith("raid") else "lvm"
    direct=command(f'dre query --work work --job "$JOB" | jq -c .{inventory}')
    compact="dre compose --plan inspection.json --list"
    steps=command(compact)
    before=tokens(inv)
    initial=part=page(exe,plan)
    assert initial["total"]==total and key(plan,inv)==initial["snapshot"]
    returned=tokens(initial)
    pages=1
    while "next" in part:
        steps+=command(f'{compact} --snapshot {initial["snapshot"]} --offset {part["next"]}')
        part=page(exe,plan,"--snapshot",initial["snapshot"],"--offset",part["next"])
        pages+=1
        returned+=tokens(part)
    one=page(exe,plan,"--limit",128)
    assert one["total"]==total and not one.get("next")
    print("RU03f tokens",label,total,pages,before,tokens(initial),returned,tokens(one),direct,steps,command(compact+" --limit 128"),flush=True)


def arrays(exe,enc,level,width):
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
        counts(exe,enc,f"raid{level}x{width}",plan,r["md"],1)


def logical(exe,enc,case):
    with TemporaryDirectory() as td:
        root=Path(td)
        if case=="classic":
            now,_,_,cow,_=basecase()
            paths=image(root,now,cow)
            n=2
        elif case=="thin":
            paths=fixture(root)[0]
            n=5
        else:
            n=int(case)
            paths={0:pv(root,"synthetic",0,group(count=1,lvs=many(n)))}
        members=[dict(id=f"pv{i}",path=str(path)) for i,path in sorted(paths.items())]
        plan,_,r=inspect(exe,root,dict(members=members),"--inspect-lvm")
        assert r["summary"]["status"]=="completed"
        counts(exe,enc,"lv"+case,plan,r["lvm"],n)


if __name__=="__main__":
    require_lab()
    if not os.getenv("TIKTOKEN_CACHE_DIR"):
        raise SystemExit("use the cached encoding")
    import tiktoken
    import tiktoken.load
    tiktoken.load.read_file=offline
    assert tiktoken.__version__=="0.12.0"
    enc=tiktoken.get_encoding("o200k_base")
    exe=Path(sys.argv[1]).resolve()
    for level,width in ((1,2),(5,4),(6,8)):
        arrays(exe,enc,level,width)
    for case in ("1","classic","thin","24","64"):
        logical(exe,enc,case)

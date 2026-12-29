"""RU03f. Check offline choices against independent inspections and proposals."""
import json
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli,digest
from compose_md import inspect, snapshots
from compose_lvm import select
from lvm import group,volume,stripe,pv,PE
from md import UUID
from member_disks import grant,payload,table,OPTION
from restart import encoded,snapshot


def page(exe,plan,*args):
    # The command deliberately sends compact JSON. Measure the same bytes.
    data=subprocess.check_output([exe,"compose","--plan",plan,"--list",*map(str,args)],timeout=40)
    result=json.loads(data)
    assert data==encoded(result)+b"\n"
    assert str(plan.parent).encode() not in data
    return result


def key(plan,inv):
    prefix="dre/choices/1:"+json.loads(plan.read_text())["id"]+":"
    return digest((prefix+digest(encoded(inv))).encode())


def verify(exe,plan,inv,mode,levels,prior=None):
    source=encoded(inv)
    proof=key(plan,inv)
    first=page(exe,plan,"--limit",128)
    assert first.get("next") is None and first["offset"]==0 and first["mode"]==mode
    assert first["snapshot"]==proof and first["status"]==inv["status"]
    assert set(first).issubset({"mode","status","offset","total","snapshot","groups","arrays"})
    def unpack(result):
        if mode=="md":
            return [(x["array"],x) for x in result.get("arrays",[])]
        return [({k:v for k,v in g.items() if k!="volumes"},x)
                for g in result.get("groups",[]) for x in (g.get("volumes") or [None])]
    rows=unpack(first)
    assert len(rows)==first["total"]
    for limit in levels:
        opts=["--limit",limit] if limit else []
        part=page(exe,plan,*opts)
        n=0
        while True:
            items=unpack(part)
            assert part["snapshot"]==proof and part["status"]==inv["status"]
            assert part["offset"]==n and part["mode"]==mode and part["total"]==len(rows)
            assert len(items)==min(limit or 16,len(rows)-n)
            assert items==rows[n:n+len(items)]
            n+=len(items)
            if n==len(rows):
                assert "next" not in part
                break
            assert part["next"]==n
            part=page(exe,plan,*opts,"--snapshot",proof,"--offset",n)
    assert encoded(inv)==source
    checked=0
    for own,x in rows:
        if x is None:
            continue
        if mode=="md":
            assert set(x).issubset({"array","level","events","clean","slots","present","status","issues",
                                    "excluded","bytes","can_compose","missing_slots"})
            array,=[v for v in inv["arrays"] if v["array"]==own]
            for k in ("level","events","status","clean"):
                assert x[k]==array.get(k,False),(k,x,array)
            assert x["slots"]==len(array["members"])
            assert x["present"]==sum(bool(v) for v in array["members"])
            opts=["--array",own]
        else:
            assert set(own).issubset({"name","id","digest","sequence","status","present","pvs","issues","hidden"})
            assert set(x).issubset({"name","id","kind","origin","bytes","issues","can_compose"})
            g,=[v for v in inv["groups"] if v["digest"]==own["digest"]]
            for k in ("id","name","sequence","status"):
                assert g[k]==own[k]
            assert len(g["physical_volumes"])==own["pvs"]
            assert sum(bool(p.get("input")) for p in g["physical_volumes"])==own["present"]
            assert any(v["id"]==x["id"] and v["name"]==x["name"] for v in g["logical_volumes"])
            opts=["--vg-digest",own["digest"],"--lv",x["name"]]
        cmd=["compose","--plan",plan,*opts]
        spec=cli(exe,*cmd,fail=not x["can_compose"])
        if prior:
            assert cli(prior,*cmd,fail=not x["can_compose"])==spec
        if x["can_compose"]:
            assert x["bytes"]==spec["views"][-1]["length"]>0
            checked+=1
        else:
            assert "bytes" not in x
    return first,checked


def controls(exe,plan,a,prior):
    cmd=["compose","--plan",plan,"--list"]
    if prior:
        cli(prior,*cmd,fail=True)
    s=a["snapshot"]
    for args in (["--offset",1],["--offset",-1],["--limit",0],["--limit",129],["--limit",-2],
                 ["--snapshot","a"],["--snapshot","0"*64],["--snapshot",s,"--offset",a["total"]+1],
                 ["--snapshot",s,"--snapshot",s],["--offset",0,"--offset",1],["--limit",1,"--limit",2],
                 ["--list"],["--list=false"],["--array",UUID.hex()],["--vg-digest",s,"--lv","test"]):
        cli(exe,*cmd,*args,fail=True)
    for opts in (["--offset",0],["--limit",1],["--snapshot",s]):
        cli(exe,*cmd[:-1],"--array",UUID.hex(),*opts,fail=True)
    p=json.loads(plan.read_text())
    p["id"]="0"*64
    other=plan.parent/"other.json"
    other.write_text(json.dumps(p))
    cli(exe,"compose","--plan",other,"--list",fail=True)
    other.unlink()


def md(exe,prior):
    for case,slots in (("normal",[0,1]),("missing",[0]),("duplicate",[0,0]),("none",[]),
                       ("stale",[0,1]),("two",[0,1,0,1])):
        with TemporaryDirectory() as td:
            root=Path(td)
            members=[]
            for i,slot in enumerate(slots):
                uid=UUID if i<2 else bytes([55])+UUID[1:]
                block=payload(slot,ident=uid,dev_id=i,events=36 if i and case=="stale" else 37)
                members.append(grant(root,i,table(512,"gpt",[block])[0]))
            if not members:
                members.append(grant(root,0,table(512,"gpt",[bytes(1<<20)])[0]))
            plan,p,r=inspect(exe,root,dict(members=members),"--inspect-md",OPTION)
            if case=="normal":
                other=root/"again"
                other.mkdir()
                alt,_,rep=inspect(exe,other,dict(members=members),"--inspect-md",OPTION)
                assert rep["md"]==r["md"]
                cli(exe,"compose","--plan",alt,"--list","--snapshot",key(plan,r["md"]),fail=True)
                cli(exe,"resume","--plan",plan,"--approve",p["id"])
            before=snapshot(root/"work"/("job-"+p["id"]))
            for m in members:
                Path(m["path"]).unlink()
            a,ok=verify(exe,plan,r["md"],"md",[1,2,0],prior)
            print("RU03f md",case,a["total"],ok,flush=True)
            if case=="normal":
                controls(exe,plan,a,prior)
            assert ok=={"normal":1,"two":2}.get(case,0)
            assert snapshot(root/"work"/("job-"+p["id"]))==before and not list((root/"out").iterdir())


def many(count):
    return [volume(f"doc{i:02}",[stripe(0,1,[("pv0",i)])]) for i in range(count)]


def logical(root,case):
    first=many(22) if case=="many" else None
    if case=="private":
        first=[volume("hidden",[stripe(0,1,[("pv0",2)])],False)]
    if case=="striped":
        first=[volume("two",[stripe(0,4,[("pv0",0),("pv1",0)])])]
    data=group(count=2 if case in ("striped","missing") else 1,lvs=first)
    paths=[pv(root,"alpha",0,data)]
    if case=="same":
        paths.append(pv(root,"beta",0,group(count=1,ident="beta"),ident="beta"))
    if case=="striped":
        paths.append(pv(root,"other",1,data))
    return dict(members=[dict(id=f"unit{i}",path=str(p)) for i,p in enumerate(paths)])


def lvm(exe,prior):
    for case in ("many","same","private","striped","missing","history","md-plain"):
        with TemporaryDirectory() as td:
            root=Path(td)
            spec=logical(root,case)
            args=["--inspect-md" if case=="md-plain" else "--inspect-lvm"]
            if case=="history":
                args+=["--lvm-history"]
            plan,p,r=inspect(exe,root,spec,*args)
            if case=="md-plain":
                # The input is an LVM fixture. Direct MD inspection may be
                # listed now but must not offer any array.
                view,ok=verify(exe,plan,r["md"],"md",[1,0,128])
                assert not ok and view["total"]==0
                cli(exe,"compose","--plan",plan,"--array",UUID.hex(),fail=True)
                print("RU03f no-array",case,flush=True)
                continue
            if case=="history":
                cli(exe,"compose","--plan",plan,"--list",fail=True)
                print("RU03f unsupported",case,flush=True)
                continue
            for m in spec["members"]:
                Path(m["path"]).unlink()
            a,ok=verify(exe,plan,r["lvm"],"lvm2",[1,2,0,128],prior)
            print("RU03f lvm",case,a["total"],ok,flush=True)
            rows=a["groups"]
            g=rows[0]
            if case=="many":
                assert ok==22 and {x["name"] for x in g["volumes"]}=={f"doc{i:02}" for i in range(22)}
                assert all(x["kind"]=="linear" and x["bytes"]==PE for x in g["volumes"])
            if case=="same":
                assert ok==2 and len(rows)==len({x["id"] for x in rows})==len({x["digest"] for x in rows})==2
                assert rows[0]["name"]==rows[1]["name"]
                assert rows[0]["volumes"][0]["name"]==rows[1]["volumes"][0]["name"]
            if case=="private":
                assert g["hidden"]==1 and "volumes" not in g and ok==0 and a["total"]==1
            if case=="striped":
                assert ok==1 and g["volumes"][0]["kind"]=="striped"
            if case=="missing":
                assert ok==0 and g["present"]==1 and g["pvs"]==2
            assert not list((root/"out").iterdir())


def reviewed(exe,plan,inv,name):
    a=page(exe,plan)
    assert a["snapshot"]==key(plan,inv)
    g,=a["groups"]
    assert g["digest"]==inv["groups"][0]["digest"]
    item,=[x for x in g["volumes"] if x["name"]==name]
    assert item["can_compose"],a
    expected="linear" if name=="base" else "thin" if name=="home" else "snapshot" if a["total"]==2 else "thin-snapshot"
    assert item["kind"]==expected
    if "snapshot" in expected:
        assert item["origin"]
    assert g["hidden"]==(1 if a["total"]==2 else 2)
    print("RU03f choice",name,item["kind"],item["bytes"],a["total"],g["hidden"],flush=True)
    spec=select(exe,plan,inv,name)
    assert item["bytes"]==spec["views"][-1]["length"]
    return spec


if __name__=="__main__":
    exe=Path(sys.argv[1]).resolve()
    prior=Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    md(exe,prior)
    lvm(exe,prior)
    snapshots(exe,reviewed,"RU03f")

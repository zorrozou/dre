"""MP01a. Read member metadata only on approved complete disk partitions."""
from pathlib import Path
import json
import struct
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest, record
from md import DEVICE, START, UUID, header, inspect
from partitions import MIB, make_table, patch_array
from storage import storage_job
from restart import encoded

OPTION = "--member-partitions"
SIZE = 64 << 10
AT = 157


def payload(slot, version="1.2", **kwargs):
    pos, hdr = header(slot, version, level=1, unit=0, layout=0, count=2,
                      data=SIZE, **kwargs)
    data = bytearray(DEVICE)
    data[pos:pos+len(hdr)] = hdr
    start = START if version in ("1.1", "1.2") else 0
    rec = record()
    data[start+AT:start+AT+len(rec)] = rec
    return data


def table(sector, scheme, blocks, *, logical=False):
    spec = ""
    if logical:
        assert sector == 512 and scheme == "dos" and len(blocks) == 1
        spec += "start=2048,size=36864,type=5\n"
    for i, data in enumerate(blocks):
        kind = 'linux,name="not-an-array"' if scheme == "gpt" else "83"
        first = (2+10*i)*MIB//sector
        assert len(data) % sector == 0
        spec += f"start={first},size={len(data)//sector},type={kind}\n"
    raw, parts = make_table(sector, scheme, spec)
    if logical:
        parts = parts[1:]
    assert len(parts) == len(blocks)
    starts = []
    for p, data in zip(parts, blocks):
        start = p["start"]*sector
        assert len(data) == p["size"]*sector
        raw[start:start+len(data)] = data
        starts.append(start)
    return raw, starts


def grant(root, idx, data):
    path = root / ("disk-" + str(idx))
    prefix = 131 + idx
    with path.open("xb") as stream:
        stream.write(b"H"*prefix)
        stream.write(data)
        stream.write(b"unavailable-tail")
    path.chmod(0o400)
    return dict(id="disk"+str(idx), path=str(path), read=dict(offset=prefix,length=len(data)))


def sub_grant(m, start, length):
    return {**m, "read":dict(offset=m["read"]["offset"]+start,length=length)}


def decode(inv):
    result = {}
    for d in inv["disks"]:
        for p in d.get("partitions", ()):
            if "input" in p:
                assert p["input"] not in result
                result[p["input"]] = d["id"], p
    return result


def exercise(exe, scheme, sector, version, logical=False):
    with TemporaryDirectory() as td:
        root = Path(td)
        members, plain, hashes = [], [], []
        for i in range(2):
            raw, (start,) = table(sector, scheme, [payload(1-i,version)], logical=logical)
            m = grant(root, i, raw)
            members.append(m)
            hashes.append(digest(Path(m["path"]).read_bytes()))
            plain.append(sub_grant(m,start,DEVICE))
        opts = [OPTION] + (["--sector-size",sector] if scheme=="dos" else [])
        direct, known = inspect(exe,root,plain)
        before, empty = inspect(exe,root,members)
        assert before["status"] == "partial" and not empty.get("arrays") and "disks" not in empty
        result, found = inspect(exe,root,members,opts)
        assert result["status"] == direct["status"] == "completed", found
        assert "not-an-array" not in json.dumps(found)
        assert len(found["disks"]) == 2 and len(found["inputs"]) == 2
        ids = decode(found)
        assert [ids[x][0] for x in found["arrays"][0]["members"]] == ["disk1","disk0"]
        assert found["arrays"][0] == {**known["arrays"][0], "members":found["arrays"][0]["members"]}
        checked = {m["id"]:m for m in known["inputs"]}
        layers, used = [], []
        for m in found["inputs"]:
            parent, part = ids[m["id"]]
            assert m == {**checked[parent], "id":m["id"]}
            assert part["number"] == (5 if logical else 1)
            assert part["span"] == dict(offset=start,length=DEVICE)
            assert "possible_clone" not in part
            layers.append(dict(id=m["id"],kind="slice",inputs=[parent],**part["span"]))
            used.append(m["id"])
        assert all(d["status"]=="consistent" and d["sector_size"]==sector and
                   d["scheme"]==("gpt" if scheme=="gpt" else "mbr") for d in found["disks"])
        # The independent recovery request is explicit. Inventory never exports bytes.
        layers.append(dict(id="array",kind="md",inputs=used,md=dict(array=UUID.hex(),events=37)))
        report, out = storage_job(exe,root,dict(members=members,views=layers,target="array"),
                                  ["--driver","lucene"])
        assert out == [record()] and report["summary"]["status"]=="completed"
        item = report["candidates"][0]["content"][0]
        src = next(m for m in members if m["id"]==item["source_id"])
        base = 0 if version in ("0.90","1.0") else START
        assert item["physical"]==src["read"]["offset"]+start+base+AT, item
        assert hashes == [digest(Path(m["path"]).read_bytes()) for m in members]
        cost = result["read_bytes"]
        inspect(exe,root,members,[*opts,"--max-read",cost-1],fail=True)
        print("MP01a recovered",scheme,sector,version,int(logical),cost,len(out[0]),flush=True)



def faults(exe):
    seq = ("backup-only","conflict","missing-window","cropped","same","disk-id","part-id",
           "identical","stale","other","outside","whole")
    for mode in seq:
        with TemporaryDirectory() as td:
            root = Path(td)
            first, (at,) = table(512, "gpt", [payload(0)])
            second, _ = table(512, "gpt", [payload(1, events=36 if mode=="stale" else 37)])
            tail = len(second)//512-1
            def patch_id(buf, start):
                buf[start+16:start+32] = first[1024+16:1024+32]
            def patch_name(buf, start):
                buf[start+56] ^= 1
            if mode == "backup-only":
                second[512+16] ^= 1
            if mode == "conflict":
                patch_array(second,512,tail,patch_name)
            if mode == "disk-id":
                for pos in (512,tail*512):
                    second[pos+56:pos+72] = first[pos+56:pos+72]
                    patch_array(second,512,pos//512,lambda *args:None)
            if mode == "part-id":
                for lba in (1,tail):
                    patch_array(second,512,lba,patch_id)
            if mode == "cropped":
                second = second[:at+DEVICE-1]
            if mode == "identical":
                second = first
            if mode == "same":
                first, _ = table(512,"gpt",[payload(0),payload(1)])
            if mode == "other":
                second, _ = table(512,"gpt",[payload(1),bytes(DEVICE)])
            if mode == "whole":
                second = payload(1)
            if mode == "outside":
                # A valid MD record *outside* the declared partition is not a member.
                second[at+4096:at+8192] = bytes(4096)
                second[at+DEVICE+4096:at+DEVICE+8192] = payload(1)[4096:8192]
            members = [grant(root,0,first)]
            if mode != "same":
                members.append(grant(root,1,second))
            if mode == "missing-window":
                m = members[-1]
                m["gaps"]=[dict(offset=m["read"]["offset"]+at+4096+19,length=1)]
            s, inv = inspect(exe,root,members,[OPTION])
            assert s["status"]=="partial" and inv["status"]=="partial", (mode,inv)
            d = inv["disks"][-1]
            a, = inv["arrays"]
            if mode in ("same","disk-id","part-id","identical"):
                assert a["status"]=="ambiguous" and not any(a["members"]), (mode,a)
                assert len(a["excluded"])==2
                if mode!="same":
                    assert all(p["possible_clone"] for _,p in decode(inv).values())
            elif mode in ("other","backup-only"):
                assert a["status"]=="consistent" and all(a["members"])
                if mode=="backup-only":
                    assert d["status"]=="degraded" and d["issues"]
                else:
                    assert len(inv["inputs"])==3 and inv["inputs"][-1]["status"]=="unrecognized"
            else:
                assert a["status"]=="degraded" and a["members"][0] and not a["members"][1], (mode,a)
                if mode == "conflict":
                    assert d["status"]=="conflict" and "partitions" not in d
                if mode == "cropped":
                    assert d["status"]=="degraded" and "input" not in d["partitions"][0]
                if mode == "whole":
                    assert d["status"]=="unknown"
                if mode in ("cropped","conflict","whole"):
                    assert len(inv["inputs"])==1
                if mode in ("missing-window","outside"):
                    assert inv["inputs"][-1]["status"]==("unavailable" if mode=="missing-window" else "unrecognized")
                if mode == "stale":
                    assert len(a["excluded"])==1
            print("MP01a fault",mode,d["status"],a["status"],len(inv["inputs"]),flush=True)



def controls(exe,work,auth,job,src):
    statefile = work / ("job-"+job) / "state.json"
    original = statefile.read_bytes()
    query = ("query","--work",work,"--job",job)
    for i in range(21):
        wrapper = json.loads(original)
        state = wrapper["body"]
        inv = state["report"]["md"]
        d, = inv["disks"]
        part, = d["partitions"]
        m, = inv["inputs"]
        a, = inv["arrays"]
        p, = [x for x in m["probes"] if x["status"]=="valid"]
        assert digest(encoded(inv))==state["source_digest"]
        assert digest(encoded(state))==wrapper["digest"]
        if i==0: d["size"]+=1
        if i==1: d["id"]="unknown"
        if i==2: part["span"]["length"]+=512
        if i==3: part["span"]["offset"]+=1
        if i==4: part["input"]="different"
        if i==5: d["status"]="conflict"
        if i==6: d["sector_size"]=2048
        if i==7: p["offset"]+=1
        if i==8: p["record"]["count"]=2147483647
        if i==9: p["record"]["slot"]=-1
        if i==10: p["record"]["data"]["offset"]=DEVICE
        if i==11: p["record"]["events"]+=1
        if i==12: m["probes"].pop()
        if i==13: a["members"].reverse()
        if i==14: a["status"]="consistent"
        if i==15: part["possible_clone"]=True
        if i==16: inv["status"]="consistent"
        if i==17: state["report"]["summary"]["md_arrays"]=2
        if i==18: del state["plan"]["request"]["member_partitions"]
        if i==19: d["partitions"].append(dict(part))
        if i==20: d["layout_digest"]="0"*64
        if i!=20:
            state["source_digest"]=digest(encoded(inv))
        wrapper["digest"]=digest(encoded(state))
        altered = encoded(wrapper)
        statefile.write_bytes(altered)
        cli(exe,*query,fail=True)
        cli(exe,"resume",*auth,fail=True)
        assert statefile.read_bytes()==altered
    statefile.write_bytes(original)
    cli(exe,"resume",*auth)
    other = src.with_name("held-out")
    src.rename(other)
    assert cli(exe,*query)["md"]["arrays"]
    cli(exe,"resume",*auth,fail=True)
    other.rename(src)
    print("MP01a controls",21,flush=True)


def authorization(exe, old):
    with TemporaryDirectory() as td:
        root = Path(td)
        data, _ = table(512, "gpt", [payload(0)])
        src, work, out, plan = [root/x for x in ("disk","work","out","plan")]
        src.write_bytes(data)
        src.chmod(0o400)
        work.mkdir()
        out.mkdir()
        args = ["plan","--source",src,"--work",work,"--output",out]
        invalid = [[],["--layout"],["--find-volumes"],["--inspect-lvm","--partition",1],
                   ["--inspect-md","--partition",1],["--inspect-md","--driver","lucene"],
                   ["--inspect-md","--sector-size",1024],["--inspect-md","--include-live"]]
        for flags in invalid:
            cli(exe,*args,OPTION,*flags,fail=True)
        cli(exe,*args,"--inspect-md","--sector-size",512,fail=True)
        raw = cli(exe,*args,"--inspect-md")
        p = cli(exe,*args,"--inspect-md",OPTION)
        assert p["id"]!=raw["id"] and p["request"]["member_partitions"]
        if old:
            assert raw == cli(old,*args,"--inspect-md")
            cli(old,*args,"--inspect-md",OPTION,fail=True)
        plan.write_text(json.dumps(p))
        auth = ("--plan",plan,"--approve",p["id"])
        cli(exe,"run","--plan",plan,"--approve",raw["id"],fail=True)
        assert not list(work.iterdir()) and not list(out.iterdir())
        s = cli(exe,"run",*auth)
        r = cli(exe,"query","--work",work,"--job",p["id"])
        assert len(r["md"]["disks"])==len(r["md"]["inputs"])==1
        assert s["status"]=="partial" and not list(out.iterdir())
        cli(exe,"resume",*auth)
        controls(exe,work,auth,p["id"],src)
        print("MP01a approvals",len(invalid)+2,int(old is not None),flush=True)

def main(exe):
    for i,version in enumerate(("0.90","1.0","1.1","1.2")):
        exercise(exe,"gpt",512 if i%2==0 else 4096,version)
    exercise(exe,"dos",512,"1.2")
    exercise(exe,"dos",4096,"1.0")
    exercise(exe,"dos",512,"1.1",True)
    faults(exe)
    authorization(exe,Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)==3 else None)


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve(strict=True))

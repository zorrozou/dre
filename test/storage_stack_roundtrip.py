"""IT04d. Run each identical MD + thin + driver pack twice on the host."""
from copy import deepcopy
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from zipfile import ZipFile

from platform_roundtrip import digest
from storage_pack import add
from storage_stack_pack import generate
from storage_roundtrip import replay


def controls(runner,root,bundle,manifest):
    modes = ("order","switch","target","array","input","member","offset","missing",
             "mapping","zero","origin","version","format","receipt")
    for mode in modes:
        mismatch = deepcopy(manifest)
        index = {c["key"]:c for c in mismatch["cases"]}
        good = index["s45-lucene-one"]
        loss = index["s45-lucene-two"]
        v,a = good["views"]
        if mode=="order": good["views"].reverse()
        if mode=="switch": v["lvm"]["lv"] = "home"
        if mode=="target": good["target"] = "array"
        if mode=="array": a["kind"] = "lvm2"
        if mode=="input": v["inputs"] = [a["inputs"][0]]
        if mode=="member": good["members"][0]["id"] = "leaf2"
        if mode=="offset": good["reads"] = dict(leaf2=dict(offset=0,length=512))
        if mode=="missing": loss["members"][1]["gaps"][0]["length"] -= 1
        if mode=="mapping": good["answer"]["candidates"][0]["content"][0]["mapping"]["logical"] += 1
        if mode=="zero":
            loss["coverage"]["known_zero"] += 73
            loss["coverage"]["missing"] = 0
        if mode=="origin": good["lvm"][0]["thin"]["origin"] = "other"
        if mode=="version": index["s45-ext4-one"]["answer"]["drivers"][0]["version"] = "other"
        if mode=="format": good["assemblies"][0]["level"] = 6
        if mode=="receipt": index["s45-lucene-parts"]["answer"]["receipts"][0]["sha256"] = "4"*64
        damaged = root/(mode+".zip")
        with ZipFile(bundle) as source, ZipFile(damaged,"x") as dest:
            for f in source.infolist():
                if f.filename!="storage.json":
                    add(dest,f.filename,source.read(f))
            add(dest,"storage.json",json.dumps(mismatch,separators=(",",":")).encode())
        replay(runner,root,damaged,digest(damaged),mode,None)
        damaged.unlink()
    return len(modes)


def check(exe,runner,root,previous):
    bundle = root/"raid-thin.zip"
    pin = generate(exe,bundle,previous)
    with ZipFile(bundle) as z:
        manifest = json.loads(z.read("storage.json"))
    first = replay(runner,root,bundle,pin,"one",manifest)
    second = replay(runner,root,bundle,pin,"复核 快照",manifest)
    assert first==second
    rows = first["Cases"]
    for mode,expected in (("one",(0,0,270716)),("two",(4,292,6)),("parts",(4,292,274623))):
        group = [r for r in rows if r["Key"].endswith("-"+mode)]
        summary = [sum(r["Status"]=="partial" for r in group)]
        summary += [sum(r[k] for r in group) for k in ("Missing","Written")]
        assert len(group)==4 and tuple(summary)==expected
        totals = [sum(r.get(k,0) for r in group) for k in ("Direct","Rebuilt","KnownZero","Missing","Candidates","Delivered","Written")]
        assert sum(totals[:4])==520355840
        print("IT04d host",first["OS"],first["Arch"],mode,*totals,flush=True)
        print("IT04d result",mode,len(group),*summary,flush=True)
    tests = controls(runner,root,bundle,manifest)
    assert digest(bundle)==pin
    print("IT04d result controls",2,tests,len(rows),flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1" or os.geteuid()==0 or len(sys.argv) not in (3,4):
        raise SystemExit("use the Linux fixture lab with CLI, platformcheck and optional prior CLI")
    args = [Path(p).resolve(strict=True) for p in sys.argv[1:]]
    with TemporaryDirectory() as home:
        check(args[0],args[1],Path(home).resolve(),args[2] if len(args)>2 else None)

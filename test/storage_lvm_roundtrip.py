"""IT04c. Rebuild the LVM2 suite from ordinary files without system tools."""
from copy import deepcopy
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from zipfile import ZipFile

from platform_roundtrip import digest
from storage_lvm_pack import generate
from storage_pack import add
from storage_roundtrip import replay


def controls(runner,root,bundle,manifest):
    modes = ("format","offset","extra-read","prefix","source","path","members","backup",
             "volume","layout","md","version","selection","zero","snapshot","thin")
    for mode in modes:
        mismatch = deepcopy(manifest)
        allcases = {s["key"]:s for s in mismatch["cases"]}
        c = allcases["s19-linear"]
        v = c["views"][0]
        if mode=="format": mismatch["format"] = "dre-storage/1"
        if mode=="offset": c["reads"]["disk0"]["offset"] += 1
        if mode=="extra-read": c["reads"]["extra"] = dict(offset=0,length=1)
        if mode=="prefix": c["reads"]["disk1"]["length"] = c["members"][1]["size"]
        if mode=="source": c["members"][0]["id"] = "disk1"
        if mode=="path": c["members"][0]["path"] = "forbidden"
        if mode=="members": v["inputs"].reverse()
        if mode=="backup": allcases["s23-backup"]["views"][0]["lvm"]["backup"] = "disk0"
        if mode=="volume": v["lvm"]["lv"] = "prior"
        if mode=="layout": v["kind"] = "slice"
        if mode=="md": c["assemblies"] = [{}]
        if mode=="version": c["lvm"][0]["storage_version"] = "a"*64
        if mode=="selection": c["lvm"][0]["selection"] = "pinned"
        if mode=="zero":
            cov = allcases["s41-gap"]["coverage"]
            cov["known_zero"] += 23
            cov["missing"] -= 23
        if mode=="snapshot": allcases["s34-prior"]["lvm"][0]["snapshot"]["exceptions"] -= 1
        if mode=="thin": allcases["s40-prior"]["lvm"][0]["thin"]["capture_consistency"] = "verified"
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
    bundle = root/"pvs.zip"
    pin = generate(exe,bundle)
    if previous:
        other = root/"earlier.zip"
        assert generate(previous,other)==pin
        assert other.read_bytes()==bundle.read_bytes()
        print("IT04c repeat",pin,flush=True)
    with ZipFile(bundle) as z:
        manifest = json.loads(z.read("storage.json"))
    first = replay(runner,root,bundle,pin,"one",manifest)
    second = replay(runner,root,bundle,pin,"复验 卷",manifest)
    assert first==second
    rows = first["Cases"]
    summary = [sum(row.get(k,0) for row in rows) for k in ("Direct","Rebuilt","KnownZero","Missing","Delivered","Written")]
    assert summary==[3735492,0,655360,393276,22,68231],summary
    assert sum(summary[:4])==sum(c["read"]["length"] for c in manifest["cases"])
    tests = controls(runner,root,bundle,manifest)
    assert digest(bundle)==pin
    print("IT04c result replay",first["OS"],first["Arch"],len(rows),sum(r["Status"]=="partial" for r in rows),*summary,flush=True)
    print("IT04c result controls",2,tests,len(rows),flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0 or len(sys.argv) not in (3,4):
        raise SystemExit("use the Linux fixture lab with CLI, platformcheck and optional prior CLI")
    args = [Path(p).resolve(strict=True) for p in sys.argv[1:]]
    with TemporaryDirectory() as home:
        check(args[0],args[1],Path(home).resolve(),args[2] if len(args)>2 else None)

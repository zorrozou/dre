"""IT04b. Replay an unchanged storage pack twice using the standalone runner."""
from copy import deepcopy
import json
import os
from pathlib import Path
import platform
import subprocess
import sys
from tempfile import TemporaryDirectory
from zipfile import ZipFile

from platform_roundtrip import digest
from storage_pack import add,generate


def replay(runner,root,bundle,pin,title,manifest,*,flag=True):
    work = root/title
    work.mkdir()
    keep = work/"existing"
    keep.write_bytes(b"keep")
    cmd = [runner,"-bundle",bundle,"-sha256",pin,"-work",work]
    if flag:
        cmd.append("-storage")
    result = subprocess.run(cmd,cwd=work,env=dict(PATH="",TMPDIR=str(keep),HOME=str(keep)),
                            stdin=subprocess.DEVNULL,capture_output=True,timeout=240)
    assert list(work.iterdir())==[keep] and keep.read_bytes()==b"keep"
    if manifest is None:
        assert result.returncode==1 and not result.stdout and result.stderr,(title,result.returncode)
        return
    assert result.returncode==0 and not result.stderr,(title,result.stderr[:240])
    report = json.loads(result.stdout)
    assert report["SHA256"]==pin==digest(bundle) and report["OS"]==sys.platform
    assert report["Arch"]=={"x86_64":"amd64","aarch64":"arm64"}[platform.machine()]
    for c,row in zip(manifest["cases"],report["Cases"],strict=True):
        a,cov = c["answer"],c["coverage"]
        assert row==dict(Key=c["key"],Status=a["status"],Digest=c["digest"],
                         Candidates=len(a["candidates"]),Delivered=len(a["receipts"]),Written=a["written"],
                         Direct=cov["direct"],Rebuilt=cov["rebuilt"],Missing=cov["missing"],
                         **({"KnownZero":cov["known_zero"]} if cov["known_zero"] else {})),c["key"]
    return report


def controls(runner,root,bundle,manifest):
    replay(runner,root,bundle,"0"*64,"pin",None)
    truncated = root/"short.zip"
    truncated.write_bytes(bundle.read_bytes()[:-1])
    replay(runner,root,truncated,digest(truncated),"truncated",None)
    alias = root/"linked.zip"
    alias.symlink_to(bundle)
    replay(runner,root,alias,digest(bundle),"link",None)
    replay(runner,root,bundle,digest(bundle),"fs05",None,flag=False)
    modes = ("format","case","path","device","size","gap","layer","extra","member","logical",
             "assembly","coverage","candidate","receipt","recorded-gap","incomplete")
    # The body entries are unchanged in every control. Repacking below is
    # for malformed manifests with known pins, not a transport damage test.
    for mode in modes:
        mismatch = deepcopy(manifest)
        c = mismatch["cases"][0]
        m = c["members"][0]
        if mode=="format": mismatch["format"] = "dre-fs05/1"
        if mode=="case": c["key"] = "unexpected"
        if mode=="path": m["path"] = "forbidden"
        if mode=="device": m["device"] = True
        if mode=="size": m["size"] += 1
        if mode=="gap": m["gaps"] = [dict(offset=m["size"],length=1)]
        if mode=="layer": c["views"][0]["kind"] = "linear"
        if mode=="member": m["sha256"] = "a"*64
        if mode=="logical": c["digest"] = "b"*64
        if mode=="assembly": c["assemblies"][0]["level"] = 6
        if mode=="coverage": c["coverage"]["direct"] -= 1
        if mode=="candidate": c["answer"]["candidates"][0]["grade"] = "unverified"
        if mode=="receipt": c["answer"]["receipts"][0]["sha256"] = "c"*64
        if mode=="recorded-gap": c["gaps"] = [dict(offset=0,length=1)]
        if mode=="incomplete": mismatch["cases"].pop()
        damaged = root/(mode+".zip")
        with ZipFile(bundle) as source, ZipFile(damaged,"x") as dest:
            for f in source.infolist():
                if f.filename!="storage.json":
                    add(dest,f.filename,source.read(f))
            add(dest,"storage.json",json.dumps(mismatch,separators=(",",":")).encode())
            if mode=="extra": add(dest,"unused",b"x")
        replay(runner,root,damaged,digest(damaged),mode,None)
        damaged.unlink()
    return len(modes)+4


def check(exe,runner,root,previous):
    bundle = root/"storage.zip"
    pin = generate(exe,bundle)
    if previous:
        other = root/"prior.zip"
        assert generate(previous,other)==pin
        assert other.read_bytes()==bundle.read_bytes()
        print("IT04b repeat",pin,flush=True)
    with ZipFile(bundle) as z:
        manifest = json.loads(z.read("storage.json"))
    first = replay(runner,root,bundle,pin,"one",manifest)
    second = replay(runner,root,bundle,pin,"第二 轮",manifest)
    assert first==second
    tests = controls(runner,root,bundle,manifest)
    assert digest(bundle)==pin
    rows = first["Cases"]
    summary = [sum(row[k] for row in rows) for k in ("Direct","Rebuilt","Missing","Delivered","Written")]
    assert summary==[827773,232958,132669,41,241564]
    print("IT04b result replay",first["OS"],first["Arch"],len(rows),sum(r["Status"]=="partial" for r in rows),*summary,flush=True)
    print("IT04b result controls",2,tests,len(rows),flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.geteuid()==0 or len(sys.argv) not in (3,4):
        raise SystemExit("use the Linux fixture lab with CLI, platformcheck and optional prior CLI")
    args = [Path(p).resolve(strict=True) for p in sys.argv[1:]]
    with TemporaryDirectory() as home:
        check(args[0],args[1],Path(home).resolve(),args[2] if len(args)>2 else None)

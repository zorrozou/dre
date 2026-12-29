"""IT04a. Exercise a single sealed lab bundle from independent workspaces."""
import hashlib
import json
import os
from pathlib import Path
import platform
import subprocess
import sys
from tempfile import TemporaryDirectory
import zipfile

from platform_pack import generate


def digest(path):
    with path.open("rb") as src:
        return hashlib.file_digest(src,"sha256").hexdigest()


def check(exe,runner,root):
    bundle=root/"pack.zip"
    generate(exe,bundle)
    pin=digest(bundle)
    with zipfile.ZipFile(bundle) as stream:
        cases=json.loads(stream.read("cases.json"))["cases"]

    def invoke(folder,path=bundle,checksum=pin,fail=False):
        folder.mkdir()
        keep=folder/"fs05-keep"
        keep.write_bytes(b"keep")
        result=subprocess.run([runner,"-bundle",path,"-sha256",checksum,"-work",folder],
                              cwd=folder,env={"PATH":"","HOME":str(keep),"TMPDIR":str(keep)},
                              stdin=subprocess.DEVNULL,capture_output=True,timeout=300)
        assert list(folder.iterdir())==[keep] and keep.read_bytes()==b"keep"
        assert digest(bundle)==pin
        if fail:
            assert result.returncode==1 and not result.stdout and result.stderr, result
            return
        assert result.returncode==0 and not result.stderr, result.stderr
        out=json.loads(result.stdout)
        assert out["SHA256"]==pin and out["OS"]==sys.platform and out["Arch"]=={
            "x86_64":"amd64","aarch64":"arm64"}[platform.machine()]
        rows=out["Cases"]
        assert len(rows)==2*len(cases) and rows
        for (c,key),row in zip(((c,k) for c in cases for k in ("full","loss")),rows,strict=True):
            case=c[key]
            assert row==dict(Driver=c["driver"],Version=case["drivers"][0]["version"],Loss=key=="loss",
                Candidates=len(case["candidates"]),Delivered=len(case["receipts"]),
                NameDifferences=0,Written=case["written"]),(row,key)
        return out

    a=invoke(root/"one")
    b=invoke(root/"含 空格 02")
    assert a==b
    for part in (False,True):
        rows=[r for r in a["Cases"] if r["Loss"]==part]
        values=[sum(r[k] for r in rows) for k in ("Candidates","Delivered","Written","NameDifferences")]
        print("IT04a replay",a["OS"],a["Arch"],"loss" if part else "full",len(rows),*values,flush=True)
    invoke(root/"wrong",checksum="0"*64,fail=True)
    damaged=root/"bad.zip"
    damaged.write_bytes(bundle.read_bytes()[:-1])
    invoke(root/"short",damaged,digest(damaged),fail=True)
    linked=root/"a-link"
    linked.symlink_to(bundle)
    invoke(root/"linked",linked,pin,fail=True)
    print("IT04a checks",2,3,len(a["Cases"]),flush=True)


if __name__=="__main__":
    if (not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1"
            or os.getenv("DRE_PRIVATE_MOUNT")!="1" or len(sys.argv)!=3):
        raise SystemExit("use an unprivileged Linux fixture lab with the CLI and native runner")
    with TemporaryDirectory() as home:
        check(*(Path(p).resolve(strict=True) for p in sys.argv[1:]),Path(home).resolve())

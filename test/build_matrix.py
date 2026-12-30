"""GA01a. Make isolated, non-release DRE builds and a reproducibility inventory."""
import argparse
from hashlib import file_digest, sha256
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory

MODULE="github.com/zorrozou/dre"
TARGETS=("linux/amd64","linux/arm64","darwin/amd64","darwin/arm64","windows/amd64")
LIBS={"linux":[], "windows":["kernel32.dll"],
      "darwin":["/usr/lib/libSystem.B.dylib","/usr/lib/libresolv.9.dylib"]}
FLAGS=["build","-trimpath","-buildvcs=false","-mod=readonly"]


def run(*args,**kwargs):
    return subprocess.check_output(args,stdin=subprocess.DEVNULL,timeout=420,**kwargs)


def content(path):
    with path.open("rb") as f:
        return file_digest(f,"sha256").hexdigest()


def duplicate(root,copy):
    copy.mkdir()
    files=[root/"go.mod"]
    for part in ("cmd/dre","internal","pkg"):
        files.extend(p for p in (root/part).rglob("*.go") if not p.name.endswith("_test.go"))
    inventory={}
    for path in sorted(files):
        rel=path.relative_to(root)
        assert not path.is_symlink()
        target=copy/rel
        target.parent.mkdir(parents=True,exist_ok=True)
        shutil.copyfile(path,target)
        inventory[rel.as_posix()]=content(target)
    return inventory


def clean_env(temp):
    # Intentionally disallow workspace overrides and remote module resolution.
    return dict(PATH=os.environ["PATH"],HOME=str(temp),TMPDIR=str(temp),
         GOCACHE=os.environ.get("GOCACHE",str(temp/"cache")),GOMODCACHE=str(temp/"modules"),
         GOENV="off",GOWORK="off",GOTOOLCHAIN="local",CGO_ENABLED="0",GOPROXY="off",
         GOMAXPROCS="2",GOFLAGS="-p=2",GOAMD64="v1",GOARM64="v8.0")


def notices(go_root,version,root):
    found={}
    for name in ("LICENSE","PATENTS","NOTICE"):
        path=go_root/name
        if path.is_file():
            found["go/"+name]=content(path)
    if "go/LICENSE" not in found:
        pkg="golang-"+".".join(version.removeprefix("go").split(".")[:2])+"-go"
        doc=Path("/usr/share/doc")/pkg/"copyright"
        if doc.is_file():
            found["package/"+pkg+"/copyright"]=content(doc)
    for vendor in ("src/vendor","src/cmd/vendor"):
        for file in sorted((go_root/vendor).rglob("LICENSE*")):
            if file.is_file():found["go/"+file.relative_to(go_root).as_posix()]=content(file)
    for name in ("LICENSE*","NOTICE*","COPYING*"):
        for path in sorted(root.glob(name)):
            if path.is_file():found["project/"+path.name]=content(path)
    return found


def inspect(probe,exe,target,version):
    info=json.loads(run(probe,target,exe))
    assert info["Target"]==target and info["Toolchain"]==version
    assert info["Imports"]==LIBS[target.split("/")[0]],(target,info["Imports"])
    return info


def packages(go,env,root):
    fmt='{{.ImportPath}} {{.Standard}} {{if .Module}}{{.Module.Path}} {{.Module.Main}}{{end}}'
    lines=run(go,"list","-mod=readonly","-deps","-f",fmt,"./cmd/dre",env=env,cwd=root).decode().splitlines()
    standard,own=[],[]
    for line in lines:
        name,standard_flag,*module=line.split()
        if standard_flag=="true":
            assert not module
            standard.append(name)
        else:
            assert name.startswith(MODULE+"/") and module==[MODULE,"true"],name
            own.append(name)
    assert MODULE+"/cmd/dre" in own and standard
    return sorted(own),sorted(standard)


def smoke(exe,temp):
    lab=temp/"empty runtime"
    lab.mkdir()
    bad=lab/"no-home"
    bad.write_bytes(b"keep")
    def invoke(*args):
        return json.loads(run(exe,*args,cwd=lab,env={"PATH":"","HOME":str(bad),"TMPDIR":str(bad)}))
    cap=invoke("capabilities","--details")
    for args,mode in [([],"memory"),(["--work",str(lab)],"workspace")]:
        report=invoke("selftest",*args)
        assert report["mode"]==mode and report["passed"] and report["algorithm"]==cap["algorithm"]
        assert list(lab.iterdir())==[bad] and bad.read_bytes()==b"keep"
    profiles=[{k:d[k] for k in ("name","kind","version")} for d in cap["profiles"]]
    assert len({p["name"] for p in profiles})==len(profiles)>0
    return {"algorithm":cap["algorithm"],"versions":profiles}


def output_name(target):
    return "dre-"+target.replace("/","-")+(".exe" if target.startswith("windows/") else "")


def manifest_data(raw,pin):
    assert 0<len(raw)<=4<<20 and sha256(raw).hexdigest()==pin
    obj=json.loads(raw)
    assert obj["format"]=="dre-build/1" and obj["release"] is False
    assert obj["host"]=="linux/amd64" and obj["toolchain"] and obj["host_registry"]["versions"]
    for target,item in zip(TARGETS,obj["artifacts"],strict=True):
        name=output_name(target)
        assert item["file"]==name and item["object"]["Target"]==target
        assert item["object"]["Imports"]==LIBS[target.split("/")[0]]
        assert item["object"]["Toolchain"]==obj["toolchain"]
        assert item["executed"]==(target==obj["host"])
    return obj


def verify(dest,pin):
    """Verify the pinned file set without executing any staged binary."""
    assert dest.is_dir() and not dest.is_symlink()
    manifest=dest/"builds.json"
    assert manifest.is_file() and not manifest.is_symlink() and manifest.stat().st_size<=4<<20
    obj=manifest_data(manifest.read_bytes(),pin)
    assert {p.name for p in dest.iterdir()}=={"builds.json",*(output_name(t) for t in TARGETS)}
    for item in obj["artifacts"]:
        path=dest/item["file"]
        assert path.is_file() and not path.is_symlink()
        assert 0<path.stat().st_size==item["bytes"] and content(path)==item["sha256"]
    return obj


def stage(dest,temp,cold):
    go=shutil.which("go")
    assert go and not dest.exists() and not dest.is_symlink()
    root=Path.cwd()
    mirror=temp/"source copy"
    files=duplicate(root,mirror)
    env=clean_env(temp)
    info=json.loads(run(go,"env","-json","GOHOSTOS","GOHOSTARCH","GOVERSION","GOROOT",env=env))
    host=info["GOHOSTOS"]+"/"+info["GOHOSTARCH"]
    assert host=="linux/amd64", "this verification recipe requires the Linux amd64 build lab"
    version=info["GOVERSION"]
    probe=temp/"inspect"
    run(go,*FLAGS,"-o",probe,"./test/buildprobe",env=env)
    dest.mkdir(mode=0o700)
    labels=notices(Path(info["GOROOT"]),version,root)
    builds=[]
    for target in TARGETS:
        system,arch=target.split("/")
        cross=dict(env,GOOS=system,GOARCH=arch)
        own,std=packages(go,cross,root)
        name=output_name(target)
        exe=dest/name
        run(go,*FLAGS,"-o",exe,"./cmd/dre",env=cross)
        meta=inspect(probe,exe,target,version)
        clone=temp/"duplicate"
        if cold:
            cross=dict(cross,GOCACHE=str(temp/"independent-cache"))
        run(go,*FLAGS,"-o",clone,"./cmd/dre",env=cross,cwd=mirror)
        digest=content(exe)
        assert digest==content(clone)
        assert str(root).encode() not in exe.read_bytes()
        print("GA01a equal",target,meta["Format"],len(own),len(std),len(meta["Imports"]),
              exe.stat().st_size,digest,flush=True)
        builds.append(dict(file=name,sha256=digest,bytes=exe.stat().st_size,
             object=meta,packages=own,stdlib=std,executed=target==host))
    versions=smoke(dest/"dre-linux-amd64",temp)
    records=dict(format="dre-build/1",release=False,host=host,toolchain=version,flags=FLAGS,
                 independent_cache=cold,source=files,notice_files=labels,artifacts=builds,
                 host_registry=versions)
    data=(json.dumps(records,indent=2,sort_keys=True)+"\n").encode()
    assert all(content(root/k)==v for k,v in files.items())
    assert not (temp/"modules"/"cache"/"download").exists()
    with (dest/"builds.json").open("xb") as stream:
        stream.write(data)
    assert verify(dest,sha256(data).hexdigest())==records
    print("GA01a manifest",host,len(builds),len(versions["versions"]),len(files),len(labels),
          int(cold),sha256(data).hexdigest(),flush=True)


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise SystemExit("run in the unprivileged Linux lab with assertions enabled")
    parser=argparse.ArgumentParser()
    parser.add_argument("output",type=Path)
    group=parser.add_mutually_exclusive_group()
    group.add_argument("--check",metavar="SHA256",help="only compare received files against a trusted manifest digest")
    group.add_argument("--cold",action="store_true",help="independent cache for the second build")
    args=parser.parse_args()
    os.umask(0o077)
    if args.check is not None:
        verify(args.output.absolute(),args.check)
        print("GA01a verified",len(TARGETS))
        sys.exit(0)
    with TemporaryDirectory() as td:
        stage(args.output.absolute(),Path(td).resolve(),args.cold)

"""Generate independent programs in a private directory. Never execute recovered files."""
import os
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial,packed


def build_go(system,arches):
    result={}
    with TemporaryDirectory() as temp:
        root=Path(temp)
        code=root/"sample.go"
        code.write_text("package main\nvar Body = [133]byte{3,7}\nfunc main(){println(Body[0])}\n")
        for arch in arches:
            env=dict(os.environ,GOOS=system,GOARCH=arch,CGO_ENABLED="0",GOTOOLCHAIN="local",GOPROXY="off",
                     GOFLAGS="-buildvcs=false",GOWORK="off")
            if "DRE_FORMAT_CACHE" in os.environ:
                env["GOCACHE"]=os.environ["DRE_FORMAT_CACHE"]
            out=root/f"{arch}.out"
            subprocess.run(["go","build","-p","5","-trimpath","-ldflags","-s -w -buildid=",
                            "-o",out,code.name],cwd=root,env=env,timeout=180,check=True)
            result["go-"+arch]=out.read_bytes()
    return result


def bounds(exe,src,rule,short,anchor=0):
    assert len(src)==len(set(map(digest,src.values())))
    image,pos=packed(src)
    for width in (4096,1<<20):
        s,c,r=trial(exe,image,[rule],"--window",width)
        byid={x["candidate_id"]:x["sha256"] for x in r}
        assert len(src)==len(r)==len(c),[(pos.get(x["region"]["offset"]),x["region"]["length"],x["grade"],x["evidence"][-1]) for x in c if x["id"] not in byid]
        for item in c:
            name=pos[item["region"]["offset"]]
            b=src[name]
            assert item["grade"]=="structured" and item["region"]["length"]==len(b),(name,len(b),item["region"])
            assert byid[item["id"]]==digest(b)
        assert s["written"]==sum(map(len,src.values()))
    b=src[short]
    for width in (1,3,7,19):
        _,c,r=trial(exe,b"@"+b+b,[rule],"--window",width)
        assert len(c)==len(r)==2 and all(x["sha256"]==digest(b) for x in r)
    _,c,r=trial(exe,bytes((4<<20)-1-anchor)+b+b"trailing",[rule])
    assert len(c)==len(r)==1 and r[0]["sha256"]==digest(b)
    for opts in (["--read",f"1:{len(b)-1}"],["--max-record",len(b)-1],["--directory","docs"],["--gap","0:1"]):
        assert not trial(exe,b,[rule],*opts)[2],opts
    print(rule,len(src),"objects",sum(map(len,src.values())),"bytes, adjacency, windows, marker seam, grant and record limits")

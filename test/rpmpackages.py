"""Boundaries of synthetic RPM envelopes and optional upstream-built fixtures."""
import bz2
import gzip
from hashlib import sha256,sha512,sha3_256
import json
import lzma
import os
from pathlib import Path
from random import Random
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial
from cpioarchives import rec,end
from formatcases import no_export,score,seam
from recordcases import restart


def section(region,tags):
    records=[]
    values=bytearray()
    for tag,(kind,v) in sorted(tags.items()):
        width={4:4,5:8}.get(kind,1)
        values.extend(bytes(-len(values)%width))
        count=len(v) if kind==7 else 1
        records.append(struct.pack(">4I",tag,kind,len(values),count))
        values.extend(v)
    n=len(records)+1
    first=struct.pack(">4I",region,7,len(values),16)
    values.extend(struct.pack(">2IiI",region,7,-16*n,16))
    return b"\x8e\xad\xe8\x01"+struct.pack(">3I",0,n,len(values))+first+b"".join(records)+values


def string(x,kind=6):
    return kind,x.encode("ascii")+b"\0"


def number(x,wide=False):
    return (5,struct.pack(">Q",x)) if wide else (4,struct.pack(">I",x))


def package(version=4,codec="gzip",n=91,seed=111,*,wide=False,fields=None,signature=None,delta=0):
    # Only the package envelope is under test. These tiny synthetic headers
    # need not contain the metadata required to install a real package.
    modern=version==6
    body=Random(seed).randbytes(n)
    data=(b"07070X00000000\0\0"+body+bytes(-n%4) if modern else rec("newc","./test.dat",body))+end("newc")
    payload={"gzip":lambda b:gzip.compress(b,mtime=0),"xz":lzma.compress,
             "bzip2":bz2.compress,"none":lambda b:b}[codec](data)
    hdr={1000:string("private-sample"),1001:string("1.0"),1002:string("1"),
         1124:string("cpio"),5092:string(sha256(payload).hexdigest(),8)}
    if codec!="none":
        hdr[1125]=string(codec)
    if modern:
        hdr.update({5112:number(len(payload)+delta,True),5114:number(6),
                    5121:string(sha512(payload).hexdigest()),5123:string(sha3_256(payload).hexdigest())})
    else:
        hdr[5093]=number(8)
    def encode(region,original,replace):
        for k,v in (replace or {}).items():
            if v is None: del original[k]
            else: original[k]=v
        return section(region,original)
    head=encode(63,hdr,fields)
    tags={273:string(sha256(head).hexdigest()),999:(7,bytes(10))}
    if modern: tags[279]=string(sha3_256(head).hexdigest())
    else: tags[270 if wide else 1000]=number(len(head)+len(payload)+delta,wide)
    sig=encode(62,tags,signature)
    lead=bytearray(96)
    lead[:6]=b"\xed\xab\xee\xdb"+bytes([4 if modern else 3,0])
    lead[78:80]=b"\0\5"
    return bytes(lead)+sig+bytes(-len(sig)%8)+head+payload


def samples():
    items={f"{v}-{codec}-{n}":package(v,codec,n)
           for v in (4,6) for codec in ("gzip","xz","bzip2","none") for n in (91,70123)}
    items["large-tag"]=package(4,wide=True)
    return items


def changed(raw,off,word=None):
    x=bytearray(raw)
    if word is None: x[off]^=1
    else: struct.pack_into(">I",x,off,word)
    return bytes(x)


def boundaries(b):
    def tail(at):
        k,n=struct.unpack_from(">II",b,at+8)
        return at+16+16*k+n
    sig=tail(96)
    hdr=sig+(-sig)%8
    return sig,hdr,tail(hdr)


def malformed(exe):
    raw=package()
    sig,head,payload=boundaries(raw)
    cases=[changed(raw,i) for i in (0,4,5,96,112,118,124,sig-8,head,head+20,payload-4,payload-1,payload,-2)]
    if sig!=head: cases.append(changed(raw,sig))
    cases.extend(raw[:cut] for cut in (0x15,96,110,sig-1,head-1,head+15,payload-1,payload,payload+5))
    for start in (96,head):
        for shift,w in ((8,65537),(12,1<<25),(8,0),(12,0),(24,0),(32,0),(36,5),
                        (40,0xffffffff),(44,0xffffffff),(48,0),(56,0),(60,0)):
            cases.append(changed(raw,start+shift,w))
    for v in (4,6):
        cases.extend(package(v,fields={k:x}) for k,x in (
            (1000,None),(1001,string("")),(1002,string("a"*4096)),(1124,string("tar")),
            (1125,string("xz")),(1125,string("unknown")),(1125,number(8)),
            (5092,None),(5092,string("a"*64)),(5092,string("g"*64,8)),(5092,string("a"*64,8)),
            (5093,number(11)),(5114,number(5))))
        cases.extend(package(v,signature={273:x}) for x in (None,string("f"*64)))
        cases.extend(package(v,delta=d) for d in (-1,1))
        cases.extend(changed(package(v),i) for i in (-1,-20,package(v).index(b"private-sample")))
    cases.extend(package(6,fields={k:x}) for k,x in (
        (5114,None),(5112,None),(5112,number(77)),(5112,number(2**64-1,True)),
        (5121,None),(5121,string("f"*128)),(5123,None),(5123,string("f"*64))))
    cases.extend(package(6,signature=s) for s in ({279:None},{279:string("1"*64)},{1000:number(6)}))
    cases.extend(package(4,signature=s) for s in ({1000:None},{1000:number(0)},{270:number(12,True)}))
    cases.append(package(fields={5112:number(1,True)}))
    cases.append(package(4,"none",fields={1125:number(0)}))
    for b in cases:
        no_export(exe,"rpm",b)
    for at in (0,20,98,sig-2,head+4,payload-4,payload+2,len(raw)-2):
        no_export(exe,"rpm",raw,"--gap",f"{at}:1")
    no_export(exe,"rpm",raw,"--match-sha256",digest(raw[1:]))
    seam(exe,"rpm",raw,4)
    print("FC07c RPM ruled out",len(cases),"damaged or inconsistent packages, 8 gaps and hash mismatch",flush=True)


def missing(exe):
    raw=package(6,n=100000)
    sig,head,payload=boundaries(raw)
    for pos in (91,sig-16,head+3,payload-1):
        no_export(exe,"rpm",raw,"--gap",f"{pos}:1")
    for pos in (payload+21,payload+68000,len(raw)-10):
        for extra in ([],["--allow-partial"],["--allow-partial","--match-sha256",digest(raw)]):
            _,c,r=trial(exe,raw,["rpm"],"--gap",f"{pos}:9",*extra)
            x,=c
            assert x["grade"]=="partial" and x["region"]["length"]==len(raw)
            if extra==["--allow-partial"]:
                assert x["disposition"]=="fragments" and len(r)==2,(x,r)
                assert [line["sha256"] for line in r]==[digest(raw[:pos]),digest(raw[pos+9:])]
            else: assert not r
    invalid=package(6,fields={5121:None})
    no_export(exe,"rpm",invalid,"--gap",f"{len(invalid)-6}:1")
    print("FC07c RPM v6 checked length, missing fields and 3 interior gaps, no zero fill",flush=True)


def logical(exe):
    from squashfs import make
    from streams import exercise,one,verified
    raw=package(6,"xz",n=26011)
    data=make({"a":raw,"b":raw[:-1]},alias=False)
    s,c,r=exercise(exe,data,"squashfs",formats=("rpm",))
    assert len(c)==len(r)==s["streams_checked"]==2
    assert {t["sha256"] for t in r}=={digest(raw),digest(raw[:-1])}
    for x in c:
        rec=one(x["stream_check"]["records"])
        assert "private-sample" not in json.dumps(x)
        if x["file"]["size"]==len(raw): verified(rec,"rpm",raw)
        else: assert rec["grade"]=="unverified"
    print("FC07c RPM complete and cut logical streams, metadata stays private",flush=True)


def independent():
    spec=r"""Name: dre-sample
Version: 1.0
Release: 1
Summary: Offline envelope test data
License: MIT
BuildArch: noarch
AutoReqProv: no
%description
A synthetic payload for comparing boundaries
%install
mkdir -p "%{buildroot}/usr/share/dre"
printf "%s\n" "DRE synthetic data" > "%{buildroot}/usr/share/dre/test.txt"
%files
/usr/share/dre/test.txt
"""
    encoders={"gzip":"w6.gzdio","bzip2":"w9.bzdio","xz":"w5.xzdio","zstd":"w3.zstdio","none":"w.ufdio"}
    result={}
    with TemporaryDirectory() as d:
        root=Path(d)
        source=root/"proof.spec"
        source.write_text(spec)
        (root/"db").mkdir()
        work=["--define","_dbpath "+str(root/"db")]
        def invoke(*args):
            p=subprocess.run(args,cwd=root,capture_output=True,timeout=45)
            assert p.returncode==0,(args[0],p.returncode,p.stdout[-300:],p.stderr[-300:])
            return p.stdout
        for version in (4,6):
            for kind,codec in encoders.items():
                key=f"{version}-{kind}"
                macros=[f"_topdir {root/key}",f"_rpmformat {version}","_binary_payload "+codec,
                        "__os_install_post %{nil}","__spec_install_post %{nil}","_build_id_links none","__check_files %{nil}"]
                invoke("rpmbuild",*work,*(v for arg in macros for v in ("--define",arg)),"-bb",source)
                path,=(root/key/"RPMS").rglob("*.rpm")
                q=invoke("rpm",*work,"-qp","--qf","%{NAME} %{RPMFORMAT} %{PAYLOADFORMAT} %{PAYLOADCOMPRESSOR}",path)
                fields=q.decode().strip().split()
                assert fields[:3]==["dre-sample",str(version),"cpio"],fields
                assert fields[3]==kind or kind=="none" and fields[3]=="(none)",fields
                checks=invoke("rpmkeys",*work,"--checksig","-v",path)
                assert b"Header SHA256 digest: OK" in checks and b"Payload SHA256 digest: OK" in checks
                if version==6:
                    assert b"Header SHA3-256 digest: OK" in checks and b"Payload SHA512 digest: OK" in checks
                    assert b"Payload SHA3-256 digest: OK" in checks
                result[key]=path.read_bytes()
    assert len(result)==10
    return result



if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.getuid()!=0
    exe=Path(sys.argv[1]).resolve()
    items=independent() if os.getenv("DRE_RPM_TEST")=="1" else samples()
    score(exe,"rpm",items,dict.fromkeys(items,"verified"))
    if os.getenv("DRE_RPM_TEST")=="1":
        for b in items.values():
            no_export(exe,"rpm",changed(b,-1))
            no_export(exe,"rpm",changed(b,b.index(b"dre-sample",96)))
    else:
        malformed(exe)
        missing(exe)
        logical(exe)
        if worker:=os.getenv("DRE_RESTART_TEST"):
            restart(exe,Path(worker),"rpm",[package(4+i%2*2,seed=i) for i in range(145)],at_checkpoint=64)

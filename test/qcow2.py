"""QCOW2 active tables, backing identity, explicit zero and guest recovery."""
from pathlib import Path
import os
import json
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import cli, digest, record
from storage import storage_job
from parity import fingerprint


def graph(root,size,tip,*parents):
    sources=[]
    chain=[]
    for i,(kind,data) in enumerate([("qcow2",tip),*parents]):
        name=f"disk{i}"
        path=root/name
        path.write_bytes(data)
        path.chmod(0o400)
        sources.append(dict(id=name,path=str(path)))
        if i:
            chain.append(dict(id=name,format=kind,sha256=digest(data)))
    layer=dict(id="guest",kind="qcow2",length=size,inputs=[s["id"] for s in sources])
    if chain:
        layer["qcow2"]=dict(parents=chain)
    return dict(members=sources,views=[layer],target="guest")


def trial(exe,expected,tip,*parents,flags=None):
    with TemporaryDirectory() as d:
        root=Path(d)
        spec=graph(root,len(expected),tip,*parents)
        r,b=storage_job(exe,root,spec,flags or ["--driver","lucene"])
        fingerprint(root,r,expected)
        return r,b


def command(*args):
    subprocess.run(args,check=True,timeout=30,stdout=subprocess.DEVNULL)


def convert(root,raw,options):
    src=root/"src.raw"
    dst=root/"img.qcow2"
    src.write_bytes(raw)
    command("qemu-img","convert","-f","raw","-O","qcow2","-o",options,src,dst)
    command("qemu-img","check","-q","-f","qcow2",dst)
    return dst.read_bytes()


def native(exe):
    body=record()
    raw=bytearray(4<<20)
    for pos in (65530,2097042):
        raw[pos:pos+len(body)]=body
    for version in ("0.10","1.1"):
        for block in (512,4096,65536,131072):
            with TemporaryDirectory() as d:
                tip=convert(Path(d),raw,f"cluster_size={block},compat={version}")
                r,b=trial(exe,raw,tip)
                assert len(b)==2 and b==[body,body]
                layer,=r["images"][0]["layers"]
                assert layer["version"]=={"0.10":2,"1.1":3}[version] and layer["cluster"]==block
                assert layer["length"]==len(raw) and len(layer["tables_sha256"])==64
                oracle=json.loads(subprocess.check_output(["qemu-img","map","--output=json",Path(d)/"img.qcow2"]))
                assert r["coverage"]["direct"]==sum(x["length"] for x in oracle if x["data"])
                assert r["coverage"]["known_zero"]==sum(x["length"] for x in oracle if x["zero"])
                print("Q2 native",version,block,len(tip),len(raw),len(b),r["coverage"]["known_zero"])


def minimal(size,unit,entries,fmt="",name=b"../../never-open"):
    """Write a single L2 with checked host ownership, independent of QEMU."""
    assert size<=unit*unit//8 and all(k*unit<size for k in entries)
    buf=bytearray(unit*5)
    struct.pack_into(">IIQIIQIIQQIIQ",buf,0,0x514649fb,3,160 if fmt else 0,len(name) if fmt else 0,
                     unit.bit_length()-1,size,0,1,3*unit,unit,1,0,0)
    struct.pack_into(">II",buf,96,4,104)
    if fmt:
        struct.pack_into(">II",buf,104,0xe2792aca,len(fmt))
        buf[112:112+len(fmt)]=fmt.encode()
        buf[160:160+len(name)]=name
    struct.pack_into(">Q",buf,unit,2*unit)
    struct.pack_into(">Q",buf,unit*3,(1<<63)+4*unit)
    for k,value in entries.items():
        pos=4*unit+8*k
        if value is None:
            struct.pack_into(">Q",buf,pos,1)
            continue
        assert len(value)==unit
        struct.pack_into(">Q",buf,pos,(1<<63)+len(buf))
        buf.extend(value)
    for i in range(len(buf)//unit):
        struct.pack_into(">H",buf,2*unit+2*i,1)
    return bytes(buf)


def mix():
    u=8192
    body=record()
    raw=bytearray(b"P"*(32*u))
    pos=u-8
    raw[pos:pos+len(body)]=body
    raw[5*u:5*u+len(body)]=body
    raw[19*u:19*u+len(body)]=body
    expected=bytearray(raw)
    expected[5*u:6*u]=bytes(u)
    expected[10*u:10*u+4096]=bytes(4096)
    raw[pos:pos+8]=b"X"*8
    raw[u:u+4096]=b"Y"*4096
    mid=minimal(len(raw),4096,{2:expected[u:u+4096],20:None},"raw")
    tip=minimal(len(raw),u,{0:expected[:u],5:None},"qcow2",b"https://ignored.invalid/never-open")
    return bytes(expected),tip,mid,bytes(raw)


def maps(x):
    m=x.get("mapping")
    result=[]
    while m:
        result.append((m["kind"],m.get("table")))
        m=m.get("next")
    return result


def synthetic(exe):
    expected,tip,mid,raw=mix()
    u=8192
    r,b=trial(exe,expected,tip,("qcow2",mid),("raw",raw))
    assert b==[record(),record()]
    assert r["coverage"]["known_zero"]==12288
    assert r["coverage"]["inherited"]==len(expected)-2*u
    layers=r["images"][0]["layers"]
    assert [x["input"] for x in layers]==["disk0","disk1","disk2"]
    assert [v.get("verified_sha256") for v in layers]==[None,digest(mid),digest(raw)]
    c=r["candidates"][0]["content"]
    paths=[maps(x) for x in c]
    assert any(("qcow2-data","disk0") in a for a in paths)
    assert any(("qcow2-inherit","disk0") in a and ("qcow2-data","disk1") in a for a in paths)
    assert any(("qcow2-inherit","disk1") in a and ("qcow2-raw","disk2") in a for a in paths)
    print("Q2 three layers",len(expected),"bytes, explicit zero",r["coverage"]["known_zero"],"inherited",r["coverage"]["inherited"],"3 sources for one object")
    for parents,missing in [
            ([],len(expected)-2*u),
            ([("qcow2",mid)],len(expected)-3*u)]:
        with TemporaryDirectory() as tmp:
            root=Path(tmp)
            spec=graph(root,len(expected),tip,*parents)
            r,b=storage_job(exe,root,spec,["--driver","lucene","--allow-partial"])
            assert r["images"][0]["layers"][-1]["unbound"]
            assert r["coverage"]["missing"]==missing,(r["coverage"]["missing"],missing)
            assert record() not in b
            for x in r["coverage"]["evidence"]:
                assert any(k=="qcow2-missing-parent" for k,_ in maps(x))
    # Damage in the tip cannot be substituted from a valid parent.
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        spec=graph(root,len(expected),tip,("qcow2",mid),("raw",raw))
        spec["members"][0]["gaps"]=[dict(offset=5*u+23,length=73)]
        r,b=storage_job(exe,root,spec,["--driver","lucene"])
        assert r["coverage"]["missing"]==73 and r["summary"]["gaps"]==[dict(offset=23,length=73)]
        assert b==[record(),record()]
    print("Q2 missing parents at two levels and direct gap of 73 bytes stayed unknown")


def qemu_chain(exe):
    block=65536
    body=record()
    with TemporaryDirectory() as d:
        root=Path(d)
        raw=bytearray(b"K"*(4<<20))
        for start in (100,block+300,3*block+82,17*block,20*block-269):
            raw[start:start+len(body)]=body
        base,mid,tip=root/"base",root/"mid",root/"tip"
        base.write_bytes(raw)
        def create(dst,src,fmt,unit):
            command("qemu-img","create","-q","-f","qcow2","-F",fmt,"-b",src,"-o",f"cluster_size={unit}",dst)
        def write(name,cmd):
            command("qemu-io","-f","qcow2","-c",cmd,name)
        create(mid,base,"raw",4096)
        write(mid,f"write -P 0x22 {block} 4096")
        write(mid,f"write -z {3*block} 4096")
        create(tip,mid,"qcow2",block)
        write(tip,f"write -P 0x7a {block-512} 512")
        write(tip,f"write -z {17*block} {block}")
        expected=bytearray(raw)
        expected[block-512:block]=bytes([0x7a])*512
        expected[block:block+4096]=bytes([0x22])*4096
        expected[3*block:3*block+4096]=bytes(4096)
        expected[17*block:18*block]=bytes(block)
        command("qemu-img","check","-q","-f","qcow2",tip)
        command("qemu-img","convert","-f","qcow2","-O","raw",tip,root/"oracle")
        assert (root/"oracle").read_bytes()==expected
        r,b=trial(exe,expected,tip.read_bytes(),("qcow2",mid.read_bytes()),("raw",raw))
        assert b==[body,body]
        assert r["coverage"]["inherited"]==len(raw)-2*block
        assert r["coverage"]["known_zero"]==block+4096
        print("Q2 native 3 layers, 4 KiB and 64 KiB,",len(raw),"guest bytes, zero",block+4096,"carved",len(b))


def invalid(exe):
    expected,tip,mid,raw=mix()
    u=8192
    for i,(where,mask) in enumerate([
            (0,1),(7,7),(15,0xff),(23,0xff),(31,1),(35,1),(39,1),(47,1),
            (55,1),(59,1),(63,1),(71,1),(79,1),(79,2),(79,4),(79,16),(99,1),
            (103,1),(111,0xff),(112,1),(u+7,1),(2*u+1,1),(2*u+11,1),
            (3*u,8),(3*u+7,1),(4*u,0x40),(4*u+7,2),(4*u+8,0x80)]):
        broken=bytearray(tip)
        broken[where]^=mask
        rejected(exe,len(expected),broken,mid,raw)
    for off,pointer in [(u,4*u),(3*u,(1<<63)+2*u),(4*u,(1<<63)+3*u),
                        (4*u+8,(1<<63)+5*u),(4*u+8,(1<<63)+6*u)]:
        broken=bytearray(tip)
        struct.pack_into(">Q",broken,off,pointer)
        rejected(exe,len(expected),broken,mid,raw)
    for where in [0,72,4096,u,2*u,3*u,4*u]:
        rejected(exe,len(expected),tip,mid,raw,gap=where)
    for k in ("wrong digest","unknown","member","wrong length","path","reordered","no options","wrong parent","unused"):
        rejected(exe,len(expected),tip,mid,raw,fault=k)
    print("Q2 rejected",i+1,"bit mutations, 5 aliases, 7 metadata gaps and 9 binding faults")


def rejected(exe,size,tip,mid,raw,gap=None,fault=""):
    with TemporaryDirectory() as d:
        root=Path(d)
        spec=graph(root,size,tip,("qcow2",mid),("raw",raw))
        m=spec["views"][0]
        opts=m["qcow2"]["parents"]
        if gap is not None:
            spec["members"][0]["gaps"]=[dict(offset=gap,length=1)]
        if fault=="wrong digest":
            opts[1]["sha256"]="0"*64
        elif fault=="unknown":
            opts[1]["format"]="auto"
        elif fault=="member":
            opts[1]["id"]="foreign"
        elif fault=="wrong length":
            m["length"]+=512
        elif fault=="path":
            opts[1]["path"]="must not be opened"
        elif fault=="reordered":
            m["inputs"].reverse()
        elif fault=="no options":
            del m["qcow2"]
        elif fault=="wrong parent":
            opts[1]["format"]="qcow2"
        elif fault=="unused":
            opts.pop()
        work,out=root/"work",root/"out"
        work.mkdir();out.mkdir()
        doc=root/"graph.json"
        doc.write_text(json.dumps(spec))
        plan_bad=fault in ("unknown","member","path","reordered","no options","unused")
        p=cli(exe,"plan","--storage",doc,"--driver","lucene","--work",work,"--output",out,fail=plan_bad)
        if not plan_bad:
            assert "+qcow2/1" in p["algorithm"]
            plan=root/"plan.json"
            plan.write_text(json.dumps(p))
            cli(exe,"run","--plan",plan,"--approve",p["id"],fail=True)
        assert not list(out.iterdir())


def replay(exe):
    # Change only the guest mapping, without changing even one guest byte.
    # Restore the host file timestamps and keep the same inode and length.
    from jffs2 import mini
    raw=mini()[0]
    unit=4096
    allocated={i:raw[i*unit:(i+1)*unit] for i in range(len(raw)//unit)}
    first=minimal(len(raw),unit,allocated)
    second=minimal(len(raw),unit,dict(reversed(list(allocated.items()))))
    assert first!=second and len(first)==len(second)
    args=["--driver","jffs2","--include-live"]
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        spec=graph(root,len(raw),first)
        r,b=storage_job(exe,root,spec,[*args,"--save-index"])
        assert len(b)==17
        fingerprint(root,r,raw)
        one=json.loads((root/"plan.json").read_text())
        key=r["summary"]["index_id"]
        work,out=root/"work",root/"out"
        (root/"storage.json").write_text(json.dumps(spec))
        def fresh(*options):
            p=cli(exe,"plan","--storage",root/"storage.json","--work",work,"--output",out,*args,*options)
            plan=root/(p["id"]+".json")
            plan.write_text(json.dumps(p))
            return p,("--plan",plan,"--approve",p["id"])
        def query(p):
            return cli(exe,"query","--work",work,"--job",p["id"])
        index,run=fresh("--from-index",key)
        cli(exe,"run",*run)
        old=query(index)
        assert old["summary"]["reused_index"]==key and old["images"]==r["images"]
        path=root/"disk0"
        st=path.stat()
        path.chmod(0o600)
        path.write_bytes(second)
        path.chmod(0o400)
        os.utime(path,ns=(st.st_atime_ns,st.st_mtime_ns))
        assert st.st_ino==path.stat().st_ino and st.st_mtime_ns==path.stat().st_mtime_ns
        cli(exe,"resume","--plan",root/"plan.json","--approve",one["id"],fail=True)
        cli(exe,"resume",*run,fail=True)
        assert query(index)==old
        p,bad=fresh("--from-index",key,"--object","3")
        cli(exe,"run",*bad,fail=True)
        assert not (out/("job-"+p["id"])).exists()
        changed,ok=fresh("--object","3")
        cli(exe,"run",*ok)
        after=query(changed)
        fingerprint(root,after,raw)
        assert after["images"]!=r["images"] and after["summary"]["written"]==7000
        assert after["receipts"][0]["sha256"]==digest(b[0])
    print("Q2 JFFS2 17 objects, same inode, size, mtime and guest bytes, changed mappings invalidate old job and index")


def ext4_guest(exe):
    from memberchecks import image
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        raw,body=image(root)
        opts=["--driver","ext4","--member-sha256","data="+digest(raw)]
        tip=convert(root,raw,"cluster_size=4096")
        r,b=trial(exe,raw,tip,flags=opts)
        assert b==[body] and r["verified_members"][0]["sha256"]==digest(raw)
        parent=root/"img.qcow2"
        command("qemu-img","create","-q","-f","qcow2","-F","qcow2","-b",parent,root/"child")
        child=(root/"child").read_bytes()
        r,b=trial(exe,raw,child,("qcow2",tip),flags=opts)
        assert not b and r["coverage"]["inherited"]==len(raw)
        assert any(any(t["check"]=="allocation-history" for t in x["evidence"]) for x in r["candidates"])
        print("Q2 direct ext4",len(raw),"bytes,",len(body),"deleted, inherited current-only bytes withheld")


if __name__=="__main__":
    if os.geteuid()==0 or not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1":
        raise RuntimeError("use designated lab with assertions")
    binary=Path(sys.argv[1]).resolve()
    synthetic(binary)
    invalid(binary)
    replay(binary)
    if os.getenv("DRE_QEMU")=="1":
        native(binary)
        qemu_chain(binary)
        ext4_guest(binary)

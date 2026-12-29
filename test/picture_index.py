"""FC03b.1. Synthetic multi-picture JPEG. Use no private images."""
from io import BytesIO
from pathlib import Path
import os
from tempfile import TemporaryDirectory
import struct
import sys

from acceptance import digest
from binary import trial,packed,baseline
from pictures import JPEG,block


def pil(n=2):
    from PIL import Image
    pics=[Image.new("RGB",(19+i,19),(i*72,50,65)) for i in range(n)]
    out=BytesIO()
    pics[0].save(out,"MPO",append_images=pics[1:],save_all=True)
    return out.getvalue()


def frames(raw):
    starts=[i for i in range(len(raw)) if raw[i:i+3]==b"\xff\xd8\xff"]
    return [raw[a:b] for a,b in zip(starts,starts[1:]+[len(raw)])]


def bundle(order,n,comment=0):
    # Build independent media with known marker positions. Frame lengths
    # differ, and the MP header need not directly follow the SOI.
    pack=lambda fmt,*a:struct.pack(order+fmt,*a)
    pre=block(0xe1,b"Exif\0\0II*\0\x08\0\0\0"+bytes(6)) if comment else b""
    other=[JPEG[:2]+block(0xfe,bytes([65+i%26])*(i+2))+JPEG[2:] for i in range(1,n)]
    first=JPEG[:2]+pre+(block(0xfe,b"q"*comment) if comment else b"")+JPEG[2:]
    base=2+len(pre)+8
    header=(b"II" if order=="<" else b"MM")+pack("HIH",42,8,3)
    info=(pack("HHI",0xb000,7,4)+b"0100"+pack("HHII",0xb001,4,1,n)+
          pack("HHII",0xb002,7,16*n,50)+bytes(4))
    lengths=[len(first)+8+50+16*n]+list(map(len,other))
    directory=bytearray()
    for i,size in enumerate(lengths):
        at=sum(lengths[:i])-base if i else 0
        directory+=pack("IIIHH",0 if i else 0x20030000,size,at,0,0)
    extra=block(0xe2,b"MPF\0"+header+info+directory)
    start=2+len(pre)
    data=first[:start]+extra+first[start:]+b"".join(other)
    assert list(map(len,frames(data)))==lengths
    return data


def sources(media):
    items={"ii":bundle("<",2),"mm":bundle(">",2,4),"triple":bundle(">",3,25),
           "five":bundle("<",5),"many":bundle(">",16,41),"long":bundle("<",2,60011)}
    if media:
        from PIL import Image
        items["external"]=pil()
        for label,data in items.items():
            original=frames(data)
            with Image.open(BytesIO(data)) as im:
                assert im.n_frames==len(original)
                for i,jpeg in enumerate(original):
                    im.seek(i)
                    im.load()
                    with Image.open(BytesIO(jpeg),formats=["JPEG"]) as single:
                        single.load()
                        assert im.tobytes()==single.tobytes(),(label,i)
    return items


def layout(exe,items,aligned,prior):
    blob,locations=packed(items,aligned)
    original={}
    singles={}
    for start,key in locations.items():
        raw=items[key]
        original[(start,len(raw))]=digest(raw)
        at=start
        for b in frames(raw):
            singles[(at,len(b))]=digest(b)
            at+=len(b)
    def extract(cmd,opts):
        s,c,r=trial(cmd,blob,["jpeg"],*opts)
        got={item["candidate_id"]:item["sha256"] for item in r}
        assert all(x["grade"]=="structured" and x.get("version","unknown")=="unknown" for x in c)
        out={(a["region"]["offset"],a["region"]["length"]):got[a["id"]] for a in c if a["id"] in got}
        assert len(out)==len(got)==len(r)
        return c,out
    if prior:
        _,prev=extract(prior,[])
        assert prev==singles
        print("FC03b.1 comparison",int(aligned),len(prev),len(original),flush=True)
    for opts in (["--window",17],["--window",4096,"--outer-only"]):
        c,out=extract(exe,opts)
        assert len(c)==len(original)+len(singles)
        assert len([x for x in c if x["codec"]=="jpeg-mpf"])==len(items)
        assert out==(original if "--outer-only" in opts else original|singles)
    print("FC03b.1 exact",int(aligned),len(items),len(singles),sum(map(len,items.values())),flush=True)


def controls(exe,media):
    raw=bundle("<",2)
    a,b=frames(raw)
    at=raw.index(b"MPF\0")+4
    changes=[
        (0,b"MM"),(2,b"XX"),(4,b"\xff"*4),(8,b"\x04"),(10,b"\x01"),(12,b"\x04"),
        (14,b"\x08"),(18,b"1"),(22,b"\x00"),(24,b"\x03"),(26,b"\x02"),(30,b"\x01"),
        (30,b"\xff"*4),(34,b"\x03"),(36,b"\x04"),(38,b"\x1f"),(42,b"\x16"),
        (42,b"\xff"*4),(46,b"\x32"),(53,b"\x01"),(54,b"\xff"*4),(58,b"\x01"),
        (62,b"\x01"),(69,b"\x80"),(70,b"\x00"),(74,b"\x00"),(78,b"\x01")]
    bad=[]
    for i,value in changes:
        revised=raw[:at+i]+value+raw[at+i+len(value):]
        assert len(revised)==len(raw) and revised!=raw,i
        bad.append(revised)
    invalid=bad+[JPEG+JPEG,raw[:-1],a+b"Z"+b,bundle(">",65),raw[:2]+block(0xe2,b"MPF\0")+raw[2:]]
    if media:
        # Some encoders write a cumulative instead of individual frame
        # length in the third slot. Check the actual bytes before using it.
        data=pil(3)
        pos=data.index(b"MPF\0")+4
        count=struct.unpack_from("<I",data,pos+50+32+4)[0]
        if count!=len(frames(data)[2]):
            invalid.append(data)
    for i,source in enumerate(invalid):
        _,c,r=trial(exe,source,["jpeg"],"--outer-only")
        assert not any(x["codec"]=="jpeg-mpf" for x in c),i
        if i<len(bad):
            assert sorted(v["sha256"] for v in r)==sorted(digest(v) for v in frames(source))
    # A second, complete MPF must survive a false claim by the preceding
    # directory. Verify offsets, so an inner success cannot hide a bad start.
    for lead in (a,a[:at+70]+struct.pack("<I",len(raw))+a[at+74:]):
        _,c,r=trial(exe,lead+raw,["jpeg"],"--outer-only")
        assert [x["region"]["offset"] for x in c if x.get("codec")=="jpeg-mpf"]==[len(lead)]
        assert sorted(v["sha256"] for v in r)==sorted(map(digest,[lead,raw]))
    for off in (len(a),len(a)+12,len(raw)-2):
        _,c,r=trial(exe,raw,["jpeg"],"--allow-partial","--gap",f"{off}:1")
        assert not any(x.get("codec")=="jpeg-mpf" for x in c),off
        assert [x["sha256"] for x in r]==[digest(a)]
    for size in (len(a),len(raw)-1):
        _,c,r=trial(exe,raw,["jpeg"],"--max-record",size)
        assert not any(x["codec"]=="jpeg-mpf" for x in c)
        assert sorted(x["sha256"] for x in r)==sorted([digest(a),digest(b)])
    for chosen in (raw,a,b):
        _,_,r=trial(exe,raw,["jpeg"],"--outer-only","--match-sha256",digest(chosen))
        assert [x["sha256"] for x in r]==[digest(chosen)]
    print("FC03b.1 conflicts",len(bad),len(invalid),3,2,3,flush=True)


def stream(exe,items):
    import squashfs
    from streams import exercise
    body,pos=packed(items)
    image=squashfs.make({"camera":body},alias=False,block=65536)
    s,c,r=exercise(exe,image,"squashfs",formats=["jpeg"])
    assert [x["sha256"] for x in r]==[digest(body)]
    obj,=c
    records=obj["stream_check"]["records"]
    found={(x["region"]["offset"],x["region"]["length"]) for x in records if x.get("codec")=="jpeg-mpf"}
    assert found=={(k,len(items[v])) for k,v in pos.items()}
    assert len(records)==sum(1+len(frames(x)) for x in items.values())
    assert all(v["grade"]=="structured" and not v.get("revision") for v in records)
    print("FC03b.1 stream",len(records),len(found),s["delivered"],len(body),flush=True)


def restart(exe,raw):
    from restart import Job,compare
    worker=Path(os.environ["DRE_RESTART_TEST"]).resolve()
    originals=frames(raw)
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        data=root/"whole"
        blob=bytes((4<<20)-2)+(raw+b"!")*17
        data.write_bytes(blob)
        data.chmod(0o400)
        spec=dict(members=[dict(id="m",path=str(data))],target="m")
        for stage in ("direct","batch","validated","validation-batch","published"):
            job=Job(exe,worker,root/stage,spec,["--driver","jpeg"])
            p=job.plan()
            if stage=="direct":
                job.call("run",p)
                base=job.report(p)
            else:
                job.stop(p,stage,second=stage=="validation-batch")
            for _ in range(2):
                job.call("resume",p)
                r=job.report(p)
                compare(r,base)
                assert sorted(job.files(p,r))==sorted(([raw]+originals)*17)
        assert data.read_bytes()==blob
    print("FC03b.1 restart",4,10,len(r["receipts"]),len(raw),len(originals),flush=True)


if __name__=="__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1"
    exe=Path(sys.argv[1]).resolve()
    media=os.getenv("DRE_MEDIA")=="1"
    items=sources(media)
    prior=Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    for mode in (True,False):
        layout(exe,items,mode,prior)
    controls(exe,media)
    if media:
        stream(exe,items)
    if os.getenv("DRE_RESTART_TEST"):
        restart(exe,items["five"])
    if len(sys.argv)>3:
        with TemporaryDirectory() as temp:
            baseline(exe,items,sys.argv[3],Path(temp)/"prior",["jpeg"],"FC03b.1")

"""Contiguous MPEG Layer III frames. Use generated digital silence only."""
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
import wave

from acceptance import digest
from binary import trial
from formatcases import no_export, score
from recordcases import incomplete, restart


def crc(payload):
    value=0xffff
    for b in payload:
        for bit in range(7,-1,-1):
            feedback=(value>>15)^((b>>bit)&1)
            value=(value<<1)&0xffff
            if feedback:
                value^=0x8005
    return value.to_bytes(2,"big")


def frame(rate=44100,channels=2,protect=False,pad=0,code=9,back=0,body=b""):
    rates=(44100,48000,32000)
    version,divisor=(3,1) if rate>=32000 else ((2,2) if rate>=16000 else (0,4))
    index=rates.index(rate*divisor)
    high=version==3
    kbps=([0,32,40,48,56,64,80,96,112,128,160,192,224,256,320] if high else
          [0,8,16,24,32,40,48,56,64,80,96,112,128,144,160])[code]
    n=(144000 if high else 72000)*kbps//rate+pad
    head=bytes([255,0xe2|(version<<3)|(not protect),(code<<4)|(index<<2)|(pad<<1),
                0xc0 if channels==1 else 0])
    info_size=([17,32] if high else [9,17])[channels-1]
    info=struct.pack(">H",back<<(7 if high else 8)).ljust(info_size,b"\0")
    check=crc(head[2:]+info) if protect else b""
    result=head+check+info+body
    assert len(result)<=n
    return result.ljust(n,b"\0")


def sync(n):
    return bytes((n>>i)&127 for i in (21,14,7,0))


def id3(v=4, flags=0, extra=b"", fill=5):
    # Metadata title, encoded as ISO-8859-1 with one trailing zero.
    data=b"\0DRE\0"
    if v==2:
        title=b"TT2"+len(data).to_bytes(3,"big")+data
    else:
        title=b"TIT2"+(sync(len(data)) if v==4 else struct.pack(">I",len(data)))+bytes(2)+data
    tag=extra+title+bytes(fill)
    h=bytes([v,0,flags])+sync(len(tag))
    return b"ID3"+h+tag+(b"3DI"+h if flags&16 else b"")


def stream(n=5,kind=b"Xing",flags=3,rate=44100,protect=False):
    packets=b"".join(frame(rate,protect=protect,code=9+i%3,pad=i%2) for i in range(n))
    total=len(packets)+len(frame(rate,protect=protect))
    x=kind+struct.pack(">I",flags)
    if flags&1: x+=struct.pack(">I",n)
    if flags&2: x+=struct.pack(">I",total)
    if flags&4: x+=bytes(range(100))
    if flags&8: x+=struct.pack(">I",23)
    return frame(rate,protect=protect,body=x)+packets


def samples():
    a=frame()
    b=frame(48000,protect=True)
    return {
        "cbr":a*6,
        "crc":b*6,
        "tag":id3()+a*4,
        "id3-2":id3(2)+b*7,
        "id3-3":id3(3)+a*5+b"TAG"+b"DRE".ljust(125,b"\0"),
        "extended3":id3(3,64,struct.pack(">IHI",6,0,5))+a*5,
        "extended4":id3(4,64,sync(6)+b"\1\0")+b*8,
        "footer":id3(4,16,fill=0)+a*7,
        "large-tag":id3(fill=70000)+a*5,
        "xing":stream(),
        "info":stream(8,b"Info",15),
        "protected":stream(7,b"Info",3,48000,True),
        "fields":stream(4,flags=2),
        "count":stream(7,flags=1),
        "v2":frame(22050,1)*7,
        "v25":frame(11025,1,True)*5,
        "variable":b"".join(frame(code=i,pad=i%2) for i in range(1,15)),
        "back":id3()+a+frame(back=128)*8,
    }


def independent():
    from mp4boxes import reference_tool
    items={}
    packets=0
    indexed=0
    with TemporaryDirectory() as tmp:
        root=Path(tmp)
        wav=root/"input.wav"
        # Adjacent unlabelled streams are only separable here where the
        # sample rate changes. Test the ambiguous case separately below.
        for ch in (1,2):
            for protection in (False,True):
                for hz in (48000,44100,22050,16000,8000):
                    with wave.open(str(wav),"wb") as out:
                        out.setnchannels(ch)
                        out.setsampwidth(2)
                        out.setframerate(hz)
                        out.writeframes(bytes(hz*ch))
                    key=f"silent-{ch}-{hz}-{int(protection)}"
                    path=root/(key+".mp3")
                    env=dict(os.environ)
                    if lib:=env.get("DRE_FFLIB"):
                        env["LD_LIBRARY_PATH"]=lib+":"+env.get("LD_LIBRARY_PATH","")
                    subprocess.run([env["DRE_LAME"],"--silent","--noreplaygain","-b",
                                    "128" if hz>22050 else "48",*(["-p"] if protection else []),
                                    wav,path],check=True,timeout=30,env=env)
                    data=path.read_bytes()
                    assert bool(data[1]&1)!=protection
                    report=json.loads(reference_tool("DRE_FFPROBE","-of","json","-show_entries",
                                      "packet=pos,size:stream=channels,sample_rate",path))
                    audio,=report["streams"]
                    assert audio["channels"]==ch and int(audio["sample_rate"])==hz
                    records=report["packets"]
                    off=int(records[0]["pos"])
                    if off:
                        assert b"Info" in data[:off] or b"Xing" in data[:off]
                        indexed+=1
                    for row in records:
                        assert int(row["pos"])==off
                        off+=int(row["size"])
                        packets+=1
                    assert off==len(data)
                    items[key]=data
    print("LAME",len(items),packets,"packets",indexed,"indexes",flush=True)
    return items



def long_runs(exe):
    from acceptance import cli
    n=17001
    h=frame()
    dependent=h+frame(back=64)*(n-1)
    _,rows,got=trial(exe,dependent,["mp3"])
    assert len(rows)==len(got)==1 and got[0]["sha256"]==digest(dependent)
    independent_frames=h*n
    with TemporaryDirectory() as temp:
        root=Path(temp)
        work,out,source,path=[root/name for name in ("work","out","source","plan")]
        work.mkdir()
        out.mkdir()
        source.write_bytes(independent_frames)
        source.chmod(0o400)
        plan=cli(exe,"plan","--driver","mp3","--source",source,"--work",work,"--output",out)
        path.write_text(json.dumps(plan))
        p=subprocess.run([exe,"run","--plan",path,"--approve",plan["id"]],
                         timeout=30,capture_output=True)
        assert p.returncode!=0 and b"marker count" in p.stderr, p.stderr[:192]
        assert not any(p.is_file() for p in out.rglob("*")) and source.read_bytes()==independent_frames
    _,rows,got=trial(exe,independent_frames,["mp3"],"--max-candidates",5000)
    assert len(rows)==len(got)==1 and got[0]["sha256"]==digest(independent_frames)
    print("FC04p",n,"frames",len(independent_frames),"bytes, reservoir, marker budget and larger plan",flush=True)


def damage(exe,items):
    a=frame()
    for raw in (a, a*2, b"ID3", id3(),id3(4,16),id3(2)+a,
                b"\xff\xfb\x00\xc0"+bytes(600),
                b"\xff\xfb\xfc\x00"+bytes(600),
                b"\xff\xeb\x90\xc0"+bytes(600),
                b"\xff\xfb\x90\xc2"+bytes(600),
                frame(back=1)*6,frame(back=511)*4,
                b"\xff\xfb"*5000,bytes(5000)):
        no_export(exe,"mp3",raw)
    raw=items["info"]
    pos=raw.index(b"Info")
    _,rows,got=trial(exe,raw+b"extra",["mp3"],"--max-record",len(raw))
    assert len(rows)==len(got)==1 and got[0]["sha256"]==digest(raw)
    raw2=items["tag"]
    for shift in (1,2,3,4,7):
        off=(4<<20)-shift
        _,rows,got=trial(exe,bytes(off)+raw2+b"--",["mp3"],"--window",4096)
        assert len(got)==1 and got[0]["sha256"]==digest(raw2)
        assert rows[0]["region"]["offset"]==off
    for i in (0,1,2,3,4,5,6,7,8,9):
        # When the ID3 tag isn't usable, a valid bare stream is still
        # independently recoverable. Never attach the damaged metadata.
        _,rows,got=trial(exe,raw2,["mp3"],"--gap",f"{i}:1")
        assert len(got)==1 and got[0]["sha256"]==digest(a*4)
        assert rows[0]["region"]["offset"]==len(id3())
    for tag in (b"ID3\1"+bytes(6),b"ID3\3\xff"+bytes(5),b"ID3\4\0\1"+bytes(4),
                b"ID3\4\0\0\x80"+bytes(3),b"ID3\2\0\x40"+bytes(4),
                id3(4,64,extra=sync(1000)), id3(3,64,extra=bytes(4)),
                id3(4,16,fill=0)[:-1]+b"!",b"ID3\4\0\0"+sync(1<<26)):
        _,rows,got=trial(exe,tag+a*4,["mp3"])
        assert len(got)==1 and got[0]["sha256"]==digest(a*4)
        assert rows[0]["region"]["offset"]==len(tag)
    for bad in [0,1,0xffffffff]:
        for d in (8,12):
            image=raw[:pos+d]+bad.to_bytes(4,"big")+raw[pos+d+4:]
            _,rows,got=trial(exe,image,["mp3"])
            assert not any(x["region"]["offset"]==0 and x["grade"]=="structured" for x in rows)
            assert all(v["sha256"]!=digest(image) for v in got)
    # Truncation, limit, side-information and CRC errors. A verified
    # prefix cannot be silently promoted when a known continuation fails.
    c=frame(48000,protect=True)
    base=c*4
    for i in (2,3,4,5,6,7,21,37):
        changed=c[:i]+bytes([c[i]^1])+c[i+1:]
        incomplete(exe,"mp3",base+changed,base)
    incomplete(exe,"mp3",base+c[:-1],base)
    incomplete(exe,"mp3",base+c,base,"--gap",f"{len(base)+5}:1")
    incomplete(exe,"mp3",base+c,base,"--max-record",len(base))
    incomplete(exe,"mp3",base+b"TAG"+bytes(113),base)
    # Flipping a byte in the sound data is outside the CRC coverage.
    pos=len(base)+60
    changed=base+c[:60]+b"\1"+c[61:]
    _,rows,got=trial(exe,changed,["mp3"])
    assert len(rows)==len(got)==1 and rows[0]["grade"]=="structured"
    no_export(exe,"mp3",changed,"--match-sha256",digest(base+c))
    for options in ([],["--allow-partial"]):
        _,rows,got=trial(exe,changed,["mp3"],"--gap",f"{pos}:6",*options)
        assert len(rows)==1 and rows[0]["grade"]=="partial"
        assert len(got)==(2 if options else 0)
        if options:
            assert [(x["logical"]["offset"],x["sha256"]) for x in got]==[
                    (0,digest(changed[:pos])),(pos+6,digest(changed[pos+6:]))]
    no_export(exe,"mp3",changed,"--gap",f"{pos}:6","--match-sha256",digest(changed))
    # A single same-rate unmarked run has no evidence of two files.
    joined=a*4+a*6
    _,rows,got=trial(exe,joined,["mp3"])
    assert len(rows)==len(got)==1 and got[0]["sha256"]==digest(joined)
    no_export(exe,"mp3",joined,"--match-sha256",digest(a*4))
    no_export(exe,"mp3",joined,"--directory","reports")
    no_export(exe,"mp3",joined,"--read",f"1:{len(a)*2}")
    print("FC04p ID3 damage, exact digest, CRC scope, prefixes, metadata gaps, "
          "record limit, adjacent runs and grant boundaries",flush=True)


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1"
    exe=Path(sys.argv[1]).resolve()
    legacy=Path(sys.argv[2]).resolve() if len(sys.argv)==3 else None
    items=samples()
    score(exe,"mp3",items,dict.fromkeys(items,"structured"),legacy)
    damage(exe,items)
    long_runs(exe)
    if os.environ.get("DRE_LAME") and os.environ.get("DRE_FFPROBE"):
        other=independent()
        score(exe,"mp3",other,dict.fromkeys(other,"structured"),legacy)
    if worker:=os.getenv("DRE_RESTART_TEST"):
        # Frame positions recur in validation batches. The first
        # checkpoint lies inside a single file containing many frames.
        parts=[frame()*91,items["xing"],items["tag"],items["protected"]]
        restart(exe,Path(worker),"mp3",parts,at_checkpoint=1)
